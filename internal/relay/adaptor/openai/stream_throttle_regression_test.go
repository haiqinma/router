package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/internal/relay/outputlimit"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func collectStreamPayloads(t *testing.T, payload any, event, model string, budget int) ([]map[string]any, []int) {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	iterator, limited, err := transformSSEPayload(encoded, event, model, budget)
	if err != nil || !limited || iterator == nil {
		t.Fatalf("transform payload: limited=%t iterator=%v err=%v", limited, iterator, err)
	}
	var chunks []map[string]any
	var costs []int
	for {
		encoded, tokens, ok, err := iterator.Next()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return chunks, costs
		}
		var chunk map[string]any
		if err := json.Unmarshal(encoded, &chunk); err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, chunk)
		costs = append(costs, tokens)
	}
}

type eventByEventBody struct {
	events []string
	reads  int
	closed bool
}

func (body *eventByEventBody) Read(buffer []byte) (int, error) {
	if len(body.events) == 0 {
		return 0, io.EOF
	}
	read := copy(buffer, body.events[0])
	body.events[0] = body.events[0][read:]
	if body.events[0] == "" {
		body.events = body.events[1:]
	}
	body.reads++
	return read, nil
}

func (body *eventByEventBody) Close() error {
	body.closed = true
	return nil
}

type cancelOnStreamFlush struct {
	gin.ResponseWriter
	cancel context.CancelFunc
}

func (writer *cancelOnStreamFlush) Flush() {
	writer.cancel()
	writer.ResponseWriter.Flush()
}

func TestChatStreamStopsReadingAndClosesUpstreamAfterClientCancellation(t *testing.T) {
	setupOpenAIOutputThrottleRedis(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil).WithContext(ctx)
	c.Writer = &cancelOnStreamFlush{ResponseWriter: c.Writer, cancel: cancel}
	c.Set(outputlimit.ContextKey, outputlimit.New("disconnect-user", "disconnect-token", 10_000, 0, "gpt-4o"))
	body := &eventByEventBody{events: []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"unread\"}}]}\n\n",
		"data: [DONE]\n\n",
	}}
	resp := &http.Response{StatusCode: http.StatusOK, Body: body}
	if relayErr, _, _ := StreamHandler(c, resp, relaymode.ChatCompletions); relayErr != nil {
		t.Fatalf("stream handler error: %+v", relayErr)
	}
	if body.reads != 1 || !body.closed {
		t.Fatalf("upstream reads=%d closed=%t, want one read then close", body.reads, body.closed)
	}
	if strings.Contains(recorder.Body.String(), "[DONE]") || strings.Contains(recorder.Body.String(), "unread") {
		t.Fatal("cancelled stream emitted further content or a synthetic completion")
	}
}

func TestAnthropicThinkingAndToolDeltasUseTheirProtocolFields(t *testing.T) {
	for _, testCase := range []struct {
		deltaType string
		field     string
	}{
		{deltaType: "text_delta", field: "text"},
		{deltaType: "thinking_delta", field: "thinking"},
		{deltaType: "input_json_delta", field: "partial_json"},
	} {
		t.Run(testCase.deltaType, func(t *testing.T) {
			text := strings.Repeat("protocol field stays complete ", 12)
			chunks, costs := collectStreamPayloads(t, map[string]any{
				"type":  "content_block_delta",
				"index": 3,
				"delta": map[string]any{"type": testCase.deltaType, testCase.field: text},
			}, "content_block_delta", "claude-sonnet-5", 4)
			if len(chunks) < 2 {
				t.Fatal("expected multiple limited protocol deltas")
			}
			var joined strings.Builder
			for index, chunk := range chunks {
				delta := chunk["delta"].(map[string]any)
				if chunk["index"] != float64(3) || delta["type"] != testCase.deltaType {
					t.Fatalf("block identity changed: %#v", chunk)
				}
				joined.WriteString(delta[testCase.field].(string))
				if costs[index] <= 0 || costs[index] > 4 {
					t.Fatalf("unexpected token cost %d", costs[index])
				}
			}
			if joined.String() != text {
				t.Fatal("protocol text changed during chunking")
			}
		})
	}

	payload := []byte(`{"type":"content_block_delta","index":3,"delta":{"type":"signature_delta","signature":"opaque-signature"}}`)
	iterator, limited, err := transformSSEPayload(payload, "content_block_delta", "claude-sonnet-5", 1)
	if err != nil || limited || iterator != nil {
		t.Fatalf("signature delta must pass through: limited=%t iterator=%v err=%v", limited, iterator, err)
	}
}

func TestSplitPayloadPreservesLargeIntegerMetadata(t *testing.T) {
	const exact = "9007199254740993"
	iterator, limited, err := transformSSEPayload([]byte(`{"type":"response.output_text.delta","sequence_number":`+exact+`,"delta":"many words that require several output chunks"}`), "", "gpt-4o", 2)
	if err != nil || !limited {
		t.Fatalf("transform failed: limited=%t err=%v", limited, err)
	}
	chunks := 0
	for {
		payload, _, ok, err := iterator.Next()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(payload, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["sequence_number"]) != exact {
			t.Fatalf("large integer changed to %s", fields["sequence_number"])
		}
		chunks++
	}
	if chunks < 2 {
		t.Fatal("expected large-integer metadata in multiple chunks")
	}
}

func TestSplitChatDeltasPreserveToolIdentityAndTerminalMetadataOnce(t *testing.T) {
	argumentA := `{"query":"` + strings.Repeat("first tool ", 9) + `"}`
	argumentB := `{"query":"` + strings.Repeat("second tool ", 9) + `"}`
	legacyArgument := `{"query":"` + strings.Repeat("legacy tool ", 9) + `"}`
	content := strings.Repeat("assistant words ", 9)
	chunks, _ := collectStreamPayloads(t, map[string]any{
		"id": "chatcmpl-stable", "model": "gpt-4o", "object": "chat.completion.chunk",
		"choices": []any{
			map[string]any{
				"index": 0,
				"delta": map[string]any{
					"role": "assistant", "content": content,
					"tool_calls": []any{
						map[string]any{"index": 0, "id": "call_first", "type": "function", "function": map[string]any{"name": "lookup", "arguments": argumentA}},
						map[string]any{"index": 1, "id": "call_second", "type": "function", "function": map[string]any{"name": "search", "arguments": argumentB}},
					},
				},
				"finish_reason": "tool_calls", "logprobs": map[string]any{"content": []any{map[string]any{"token": "hello"}}},
			},
			map[string]any{
				"index":         1,
				"delta":         map[string]any{"role": "assistant", "function_call": map[string]any{"name": "legacy", "arguments": legacyArgument}},
				"finish_reason": "function_call",
			},
		},
		"usage": map[string]any{"completion_tokens": 123},
	}, "", "gpt-4o", 4)
	if len(chunks) < 4 {
		t.Fatalf("expected multiple text and tool chunks, got %d", len(chunks))
	}
	joined := map[string]string{}
	counts := map[string]int{}
	for chunkIndex, chunk := range chunks {
		if chunk["id"] != "chatcmpl-stable" || chunk["model"] != "gpt-4o" {
			t.Fatalf("response identity changed: %#v", chunk)
		}
		if usage := chunk["usage"]; usage != nil {
			counts["usage"]++
			if chunkIndex != len(chunks)-1 {
				t.Error("usage was emitted before all split content")
			}
		}
		for _, rawChoice := range chunk["choices"].([]any) {
			choice := rawChoice.(map[string]any)
			choiceIndex := int(choice["index"].(float64))
			if choice["finish_reason"] != nil {
				counts[fmt.Sprintf("finish-%d", choiceIndex)]++
				if chunkIndex != len(chunks)-1 {
					t.Error("finish reason was emitted before all split content")
				}
			}
			if choice["logprobs"] != nil {
				counts["logprobs"]++
			}
			delta := choice["delta"].(map[string]any)
			if delta["role"] != nil {
				counts[fmt.Sprintf("role-%d", choiceIndex)]++
			}
			if text, ok := delta["content"].(string); ok {
				joined["content"] += text
			}
			if calls, ok := delta["tool_calls"].([]any); ok {
				for _, rawCall := range calls {
					call := rawCall.(map[string]any)
					index := int(call["index"].(float64))
					prefix := fmt.Sprintf("tool-%d-", index)
					for _, key := range []string{"id", "type"} {
						if value, ok := call[key].(string); ok {
							joined[prefix+key] += value
						}
					}
					if function, ok := call["function"].(map[string]any); ok {
						for _, key := range []string{"name", "arguments"} {
							if value, ok := function[key].(string); ok {
								joined[prefix+key] += value
							}
						}
					}
				}
			}
			if function, ok := delta["function_call"].(map[string]any); ok {
				for _, key := range []string{"name", "arguments"} {
					if value, ok := function[key].(string); ok {
						joined["legacy-"+key] += value
					}
				}
			}
		}
	}
	for key, expected := range map[string]string{
		"content":   content,
		"tool-0-id": "call_first", "tool-0-type": "function", "tool-0-name": "lookup", "tool-0-arguments": argumentA,
		"tool-1-id": "call_second", "tool-1-type": "function", "tool-1-name": "search", "tool-1-arguments": argumentB,
		"legacy-name": "legacy", "legacy-arguments": legacyArgument,
	} {
		if got := joined[key]; got != expected {
			t.Errorf("aggregated %s = %q, want %q", key, got, expected)
		}
	}
	for _, key := range []string{"usage", "logprobs", "role-0", "role-1", "finish-0", "finish-1"} {
		if got := counts[key]; got != 1 {
			t.Errorf("metadata %s appeared %d times, want once", key, got)
		}
	}
}

func TestDataOnlyResponsesEventsAreLimitedAndKeepSequenceOrder(t *testing.T) {
	setupOpenAIOutputThrottleRedis(t)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	text := strings.Repeat("data only response delta ", 16)
	budget := CountTokenText(text, "gpt-4o") - 1
	c.Set(outputlimit.ContextKey, outputlimit.New("data-only-user", "data-only-token", 0, int64(budget), "gpt-4o"))
	for _, payload := range []map[string]any{
		{"type": "response.output_text.delta", "sequence_number": 7, "delta": text},
		{"type": "response.completed", "sequence_number": 8, "response": map[string]any{"status": "completed"}},
	} {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeResponsesSSEEvent(c, []string{"data: " + string(encoded)}, "", "gpt-4o"); err != nil {
			t.Fatal(err)
		}
	}
	var joined strings.Builder
	count := 0
	for _, event := range strings.Split(strings.TrimSpace(recorder.Body.String()), "\n\n") {
		if strings.Contains(event, "event:") {
			t.Fatal("data-only wire format unexpectedly changed")
		}
		var payload struct {
			Delta          string `json:"delta"`
			SequenceNumber int    `json:"sequence_number"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(event, "data: ")), &payload); err != nil {
			t.Fatal(err)
		}
		if want := 7 + count; payload.SequenceNumber != want {
			t.Errorf("sequence=%d, want %d", payload.SequenceNumber, want)
		}
		joined.WriteString(payload.Delta)
		count++
	}
	if count < 3 || joined.String() != text {
		t.Fatalf("data-only delta was not split intact: events=%d text-preserved=%t", count, joined.String() == text)
	}
}

func TestTinyTPSPreservesFullEstimatedUnicodeCost(t *testing.T) {
	for _, text := range []string{"🌏", "🧑", "你好🌏"} {
		t.Run(text, func(t *testing.T) {
			chunks, costs := collectStreamPayloads(t, map[string]any{"type": "response.output_text.delta", "delta": text}, "", "gpt-4o", 1)
			var joined strings.Builder
			for index, chunk := range chunks {
				delta := chunk["delta"].(string)
				if !utf8.ValidString(delta) || utf8.RuneCountInString(delta) != 1 {
					t.Fatalf("expected an indivisible valid code point, got %q", delta)
				}
				if want := CountTokenText(delta, "gpt-4o"); costs[index] != want {
					t.Errorf("cost=%d, want the full tokenizer estimate %d for %q", costs[index], want, delta)
				}
				joined.WriteString(delta)
			}
			if joined.String() != text {
				t.Fatalf("reassembled Unicode text %q, want %q", joined.String(), text)
			}
		})
	}
}
