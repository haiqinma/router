package openai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/render"
	"github.com/yeying-community/router/internal/relay/outputlimit"
)

func setupOpenAIOutputThrottleRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{
		Addr:         server.Addr(),
		MaxRetries:   0,
		DialTimeout:  100 * time.Millisecond,
		ReadTimeout:  100 * time.Millisecond,
		WriteTimeout: 100 * time.Millisecond,
	})
	previousClient, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousClient, previousEnabled
		_ = client.Close()
	})
	return server
}

func newOutputThrottleTestContext(userTPS, tokenTPS int64) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(outputlimit.ContextKey, outputlimit.New("throttle-user", "throttle-token", userTPS, tokenTPS))
	return c
}

func TestLimitedSSEPayloadSplitsResponsesTextWithoutChangingContent(t *testing.T) {
	text := strings.Repeat("A streamed sentence with exact words. ", 30)
	payload, err := json.Marshal(map[string]any{"type": "response.output_text.delta", "delta": text})
	if err != nil {
		t.Fatal(err)
	}
	c := newOutputThrottleTestContext(0, 7)
	payloads, costs, limited, err := limitedSSEPayloads(c, "response.output_text.delta", payload, "gpt-4o")
	if err != nil {
		t.Fatalf("limitedSSEPayloads: %v", err)
	}
	if !limited || len(payloads) < 2 || len(payloads) != len(costs) {
		t.Fatalf("limited=%t payloads=%d costs=%d, want multiple matching chunks", limited, len(payloads), len(costs))
	}
	var joined strings.Builder
	for index, encoded := range payloads {
		var event struct {
			Delta string `json:"delta"`
		}
		if err := json.Unmarshal(encoded, &event); err != nil {
			t.Fatal(err)
		}
		if cost := CountTokenText(event.Delta, "gpt-4o"); cost > 7 {
			t.Fatalf("chunk %d has estimated tokens %d, want at most 7", index, cost)
		}
		if costs[index] <= 0 {
			t.Fatalf("chunk %d cost=%d, want positive cost", index, costs[index])
		}
		joined.WriteString(event.Delta)
	}
	if joined.String() != text {
		t.Fatalf("reassembled delta differs from source, got %d bytes want %d", joined.Len(), len(text))
	}
}

func TestSSEPayloadIteratorPreservesUnicodeTextAcrossChunks(t *testing.T) {
	text := strings.Repeat("你好，世界🌏", 80)
	payload, err := json.Marshal(map[string]any{
		"type":  "response.output_text.delta",
		"delta": text,
	})
	if err != nil {
		t.Fatal(err)
	}
	iterator, limited, err := transformSSEPayload(payload, "response.output_text.delta", "gpt-4o", 3)
	if err != nil {
		t.Fatalf("transformSSEPayload: %v", err)
	}
	if !limited || iterator == nil {
		t.Fatal("Unicode payload was not transformed")
	}
	var joined strings.Builder
	chunks := 0
	for {
		encoded, tokens, ok, err := iterator.Next()
		if err != nil {
			t.Fatalf("iterator.Next: %v", err)
		}
		if !ok {
			break
		}
		var event struct {
			Delta string `json:"delta"`
		}
		if err := json.Unmarshal(encoded, &event); err != nil {
			t.Fatal(err)
		}
		if tokens <= 0 || tokens > 3 {
			t.Fatalf("estimated chunk tokens=%d, want 1..3", tokens)
		}
		joined.WriteString(event.Delta)
		chunks++
	}
	if chunks < 2 || joined.String() != text {
		t.Fatalf("chunks=%d text-preserved=%t", chunks, joined.String() == text)
	}
}

func TestSSEPayloadIteratorCoversReasoningSummaryAndRefusalDeltas(t *testing.T) {
	cases := []struct {
		name    string
		event   string
		payload map[string]any
		text    func([]byte) (string, error)
	}{
		{
			name:  "Responses reasoning summary",
			event: "response.reasoning_summary_text.delta",
			payload: map[string]any{
				"type":  "response.reasoning_summary_text.delta",
				"delta": strings.Repeat("reasoning ", 12),
			},
			text: func(encoded []byte) (string, error) {
				var event struct {
					Delta string `json:"delta"`
				}
				err := json.Unmarshal(encoded, &event)
				return event.Delta, err
			},
		},
		{
			name:  "Chat refusal",
			event: "",
			payload: map[string]any{"choices": []any{map[string]any{
				"delta": map[string]any{"refusal": strings.Repeat("refusal ", 12)},
			}}},
			text: func(encoded []byte) (string, error) {
				var event struct {
					Choices []struct {
						Delta struct {
							Refusal string `json:"refusal"`
						} `json:"delta"`
					} `json:"choices"`
				}
				err := json.Unmarshal(encoded, &event)
				if err != nil || len(event.Choices) == 0 {
					return "", err
				}
				return event.Choices[0].Delta.Refusal, nil
			},
		},
		{
			name: "OpenAI-compatible Chat reasoning",
			payload: map[string]any{"choices": []any{map[string]any{
				"delta": map[string]any{"reasoning": strings.Repeat("reasoning token ", 12)},
			}}},
			text: func(encoded []byte) (string, error) {
				var event struct {
					Choices []struct {
						Delta struct {
							Reasoning string `json:"reasoning"`
						} `json:"delta"`
					} `json:"choices"`
				}
				err := json.Unmarshal(encoded, &event)
				if err != nil || len(event.Choices) == 0 {
					return "", err
				}
				return event.Choices[0].Delta.Reasoning, nil
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			payload, err := json.Marshal(testCase.payload)
			if err != nil {
				t.Fatal(err)
			}
			original, err := testCase.text(payload)
			if err != nil {
				t.Fatal(err)
			}
			iterator, limited, err := transformSSEPayload(payload, testCase.event, "gpt-4o", 4)
			if err != nil || !limited || iterator == nil {
				t.Fatalf("limited=%t iterator=%v err=%v", limited, iterator, err)
			}
			var joined strings.Builder
			for {
				chunk, tokens, ok, err := iterator.Next()
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					break
				}
				if tokens > 4 {
					t.Fatalf("chunk token estimate=%d, want at most 4", tokens)
				}
				text, err := testCase.text(chunk)
				if err != nil {
					t.Fatal(err)
				}
				joined.WriteString(text)
			}
			if joined.String() != original {
				t.Fatalf("reassembled delta=%q, want %q", joined.String(), original)
			}
		})
	}
}

func BenchmarkLargeResponsesDeltaIterator(b *testing.B) {
	text := strings.Repeat("A streamed sentence with exact words. ", 8192)
	payload, err := json.Marshal(map[string]any{
		"type":  "response.output_text.delta",
		"delta": text,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for range b.N {
		iterator, limited, err := transformSSEPayload(payload, "response.output_text.delta", "gpt-4o", 64)
		if err != nil || !limited {
			b.Fatalf("transform large Responses delta: limited=%t err=%v", limited, err)
		}
		var outputBytes int
		for {
			chunk, _, ok, err := iterator.Next()
			if err != nil {
				b.Fatal(err)
			}
			if !ok {
				break
			}
			outputBytes += len(chunk)
		}
		if outputBytes < len(payload) {
			b.Fatalf("chunked output bytes=%d, source payload bytes=%d", outputBytes, len(payload))
		}
	}
}

func TestLimitedSSEPayloadSplitsChatToolArgumentsAndContent(t *testing.T) {
	argument := `{"query":"` + strings.Repeat("tool parameter ", 20) + `"}`
	content := strings.Repeat("assistant text ", 20)
	payload, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{
				"content": content,
				"tool_calls": []any{map[string]any{
					"index":    0,
					"function": map[string]any{"arguments": argument},
				}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := newOutputThrottleTestContext(0, 5)
	payloads, _, limited, err := limitedSSEPayloads(c, "", payload, "gpt-4o")
	if err != nil {
		t.Fatalf("limitedSSEPayloads: %v", err)
	}
	if !limited || len(payloads) < 4 {
		t.Fatalf("limited=%t chunks=%d, expected split text and tool arguments", limited, len(payloads))
	}
	var joinedContent strings.Builder
	var joinedArguments strings.Builder
	for _, encoded := range payloads {
		var event map[string]any
		if err := json.Unmarshal(encoded, &event); err != nil {
			t.Fatal(err)
		}
		choice := event["choices"].([]any)[0].(map[string]any)
		delta := choice["delta"].(map[string]any)
		if value, ok := delta["content"].(string); ok {
			joinedContent.WriteString(value)
		}
		if calls, ok := delta["tool_calls"].([]any); ok {
			tool := calls[0].(map[string]any)
			function := tool["function"].(map[string]any)
			if value, ok := function["arguments"].(string); ok {
				joinedArguments.WriteString(value)
			}
		}
	}
	if joinedContent.String() != content || joinedArguments.String() != argument {
		t.Fatalf("stream content or arguments changed: content=%d/%d args=%d/%d", joinedContent.Len(), len(content), joinedArguments.Len(), len(argument))
	}
}

func TestLimitedSSEPayloadSplitsAnthropicTextAndToolInput(t *testing.T) {
	text := strings.Repeat("anthropic text ", 20)
	payload, err := json.Marshal(map[string]any{
		"type":  "content_block_delta",
		"delta": map[string]any{"type": "text_delta", "text": text},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := newOutputThrottleTestContext(0, 6)
	payloads, _, limited, err := limitedSSEPayloads(c, "content_block_delta", payload, "claude-sonnet-5")
	if err != nil {
		t.Fatalf("limitedSSEPayloads: %v", err)
	}
	if !limited || len(payloads) < 2 {
		t.Fatalf("limited=%t chunks=%d, expected Anthropic text chunks", limited, len(payloads))
	}
	var joined strings.Builder
	for _, encoded := range payloads {
		var event struct {
			Delta struct {
				Text string `json:"text"`
			} `json:"delta"`
		}
		if err := json.Unmarshal(encoded, &event); err != nil {
			t.Fatal(err)
		}
		joined.WriteString(event.Delta.Text)
	}
	if joined.String() != text {
		t.Fatal("Anthropic output text changed during chunking")
	}
}

func TestSharedStringRendererThrottlesOpenAICompatibleDeltas(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set(outputlimit.ContextKey, outputlimit.New("renderer-user", "renderer-token", 10_000, 0, "gpt-4o"))

	// Whitespace is intentional. The registered transformer decodes and
	// re-encodes recognized deltas before RawStringData writes them.
	render.StringData(c, `data: { "choices": [{"delta": {"content": "hello"}}], "model": "gpt-4o" }`)

	if got, want := recorder.Body.String(), "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}],\"model\":\"gpt-4o\"}\n\n"; got != want {
		t.Fatalf("shared StringData handler output = %q, want %q", got, want)
	}
}

func TestResponsesFinalSnapshotPassesThroughWithoutChunking(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(outputlimit.ContextKey, outputlimit.New("snapshot-user", "snapshot-token", 8, 0, "gpt-4o"))
	text := strings.Repeat("complete response snapshot ", 20)
	payload, err := json.Marshal(map[string]any{
		"type": "response.output_text.done",
		"text": text,
	})
	if err != nil {
		t.Fatal(err)
	}

	render.StringData(c, "data: "+string(payload))

	if got := recorder.Body.String(); !strings.Contains(got, string(payload)) {
		t.Fatalf("final snapshot was changed or dropped, body=%q", got)
	}
}

func TestResponsesCompletedSnapshotKeepsCompleteResponsePayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(outputlimit.ContextKey, outputlimit.New("completed-user", "completed-token", 8, 0, "gpt-4o"))
	text := strings.Repeat("complete output item ", 20)
	payload, err := json.Marshal(map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"output": []any{map[string]any{
				"type":    "message",
				"content": []any{map[string]any{"type": "output_text", "text": text}},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	err = writeResponsesSSEEvent(c, []string{"event: response.completed", "data: " + string(payload)}, "response.completed", "gpt-4o")
	if err != nil {
		t.Fatalf("writeResponsesSSEEvent returned error: %v", err)
	}
	if !strings.Contains(recorder.Body.String(), string(payload)) {
		t.Fatalf("completed snapshot was changed or dropped, body=%q", recorder.Body.String())
	}
}

func TestResponsesMultiLineSSEDataIsThrottledAsOnePayload(t *testing.T) {
	setupOpenAIOutputThrottleRedis(t)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	text := strings.Repeat("multiline SSE payload stays complete ", 30)
	c.Set(outputlimit.ContextKey, outputlimit.New("multiline-user", "multiline-token", 0, 6, "gpt-4o"))
	firstDataLine := `{"type":"response.output_text.delta","sequence_number":2,`
	secondDataLine, err := json.Marshal(map[string]any{"delta": text})
	if err != nil {
		t.Fatal(err)
	}
	// The first JSON line ends with a comma and the second data field begins
	// with another JSON member. SSE clients join these fields with a newline.
	secondDataLine = []byte(strings.TrimPrefix(string(secondDataLine), "{"))
	lines := []string{
		"event: response.output_text.delta",
		"data: " + firstDataLine,
		"data: " + string(secondDataLine),
	}
	if err := writeResponsesSSEEvent(c, lines, "response.output_text.delta", "gpt-4o"); err != nil {
		t.Fatalf("write throttled multi-line Responses event: %v", err)
	}
	var joined strings.Builder
	chunks := 0
	for _, event := range strings.Split(strings.TrimSpace(recorder.Body.String()), "\n\n") {
		dataLineCount := 0
		for _, line := range strings.Split(event, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			dataLineCount++
			var delta struct {
				Delta string `json:"delta"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &delta); err != nil {
				t.Fatalf("decode split event: %v", err)
			}
			joined.WriteString(delta.Delta)
		}
		if dataLineCount != 1 {
			t.Fatalf("emitted SSE event has %d data lines, want one transformed payload", dataLineCount)
		}
		chunks++
	}
	if chunks < 2 {
		t.Fatalf("got %d events, expected the multi-line payload to be split", chunks)
	}
	if joined.String() != text {
		t.Fatalf("reassembled output differs from source, got %d bytes want %d", joined.Len(), len(text))
	}
}

func TestResponsesDeltaSplitAdvancesSequenceNumbersForFollowingEvents(t *testing.T) {
	setupOpenAIOutputThrottleRedis(t)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	text := strings.Repeat("sequence number stays ordered ", 80)
	budget := CountTokenText(text, "gpt-4o") - 1
	if budget < 1 {
		t.Fatalf("test text token count is %d, cannot create a positive split budget", budget+1)
	}
	c.Set(outputlimit.ContextKey, outputlimit.New("sequence-user", "sequence-token", 0, int64(budget), "gpt-4o"))
	delta, err := json.Marshal(map[string]any{
		"type":            "response.output_text.delta",
		"sequence_number": 4,
		"delta":           text,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeResponsesSSEEvent(c, []string{"event: response.output_text.delta", "data: " + string(delta)}, "response.output_text.delta", "gpt-4o"); err != nil {
		t.Fatalf("write split Responses delta: %v", err)
	}
	completedItem, err := json.Marshal(map[string]any{
		"type":            "response.output_item.done",
		"sequence_number": 5,
		"item":            map[string]any{"type": "message"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeResponsesSSEEvent(c, []string{"event: response.output_item.done", "data: " + string(completedItem)}, "response.output_item.done", "gpt-4o"); err != nil {
		t.Fatalf("write following Responses event: %v", err)
	}

	var sequenceNumbers []int
	var joined strings.Builder
	for _, event := range strings.Split(strings.TrimSpace(recorder.Body.String()), "\n\n") {
		var payload struct {
			Delta          string `json:"delta"`
			SequenceNumber int    `json:"sequence_number"`
		}
		dataLine := ""
		for _, line := range strings.Split(event, "\n") {
			if strings.HasPrefix(line, "data: ") {
				dataLine = strings.TrimPrefix(line, "data: ")
				break
			}
		}
		if dataLine == "" {
			continue
		}
		if err := json.Unmarshal([]byte(dataLine), &payload); err != nil {
			t.Fatalf("decode emitted event: %v", err)
		}
		sequenceNumbers = append(sequenceNumbers, payload.SequenceNumber)
		joined.WriteString(payload.Delta)
	}
	if len(sequenceNumbers) < 3 {
		t.Fatalf("got %d sequence numbers, expected split delta chunks and the following event", len(sequenceNumbers))
	}
	for index, sequence := range sequenceNumbers {
		if want := 4 + index; sequence != want {
			t.Fatalf("sequence number %d = %d, want %d. Full sequence %v", index, sequence, want, sequenceNumbers)
		}
	}
	if got := joined.String(); got != text {
		t.Fatalf("reassembled delta differs from source, got %d bytes want %d", len(got), len(text))
	}
}

type closeRedisAfterFirstFlush struct {
	gin.ResponseWriter
	closeRedis func()
	once       sync.Once
}

func (writer *closeRedisAfterFirstFlush) Flush() {
	writer.once.Do(writer.closeRedis)
	writer.ResponseWriter.Flush()
}

func TestResponsesStreamContinuesWithLocalLimitWhenRedisFailsMidStream(t *testing.T) {
	server := setupOpenAIOutputThrottleRedis(t)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	closedRedis := false
	c.Writer = &closeRedisAfterFirstFlush{
		ResponseWriter: c.Writer,
		closeRedis: func() {
			closedRedis = true
			server.Close()
		},
	}
	text := strings.Repeat("redis outage keeps this response complete ", 80)
	budget := CountTokenText(text, "gpt-4o") - 1
	if budget < 1 {
		t.Fatalf("test text token count is %d, cannot create a positive split budget", budget+1)
	}
	c.Set(outputlimit.ContextKey, outputlimit.New("redis-failure-user", "redis-failure-token", 0, int64(budget), "gpt-4o"))
	payload, err := json.Marshal(map[string]any{
		"type":  "response.output_text.delta",
		"delta": text,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeResponsesSSEEvent(c, []string{"event: response.output_text.delta", "data: " + string(payload)}, "response.output_text.delta", "gpt-4o"); err != nil {
		t.Fatalf("Redis failure terminated an in-progress stream: %v", err)
	}
	if !closedRedis {
		t.Fatal("test did not take Redis offline after the first emitted delta")
	}

	var joined strings.Builder
	chunkCount := 0
	for _, event := range strings.Split(strings.TrimSpace(recorder.Body.String()), "\n\n") {
		for _, line := range strings.Split(event, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var delta struct {
				Delta string `json:"delta"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &delta); err != nil {
				t.Fatalf("decode emitted delta: %v", err)
			}
			joined.WriteString(delta.Delta)
			chunkCount++
		}
	}
	if chunkCount < 2 {
		t.Fatalf("got %d output events, expected the oversized delta to be split", chunkCount)
	}
	if got := joined.String(); got != text {
		t.Fatalf("stream text changed during Redis fallback, got %d bytes want %d", len(got), len(text))
	}
}

func TestDirectAnthropicMessagesStreamUsesSSEThrottlePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	c.Set(outputlimit.ContextKey, outputlimit.New("direct-message-user", "direct-message-token", 10_000, 0, "claude-sonnet-5"))

	stream := strings.Join([]string{
		"event: content_block_delta",
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}`,
		"",
		"event: message_stop",
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}

	_, relayErr := relayMessagesStreamResponse(c, resp, 0, "claude-sonnet-5")
	if relayErr != nil {
		t.Fatalf("relayMessagesStreamResponse returned error: %+v", relayErr)
	}
	output := recorder.Body.String()
	if !strings.Contains(output, "event: content_block_delta\ndata: {\"delta\":{\"text\":\"hello\",\"type\":\"text_delta\"},\"type\":\"content_block_delta\"}\n\n") {
		t.Fatalf("throttled Anthropic delta missing or malformed: %q", output)
	}
	if !strings.Contains(output, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n") {
		t.Fatalf("non-text Anthropic event was not preserved: %q", output)
	}
}
