package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yeying-community/router/internal/relay/relaymode"
)

func TestStreamResponsesAccountsForMultilineDataWithoutSpace(t *testing.T) {
	c, recorder := newOpenAITestContext()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	stream := "event: response.completed\n" +
		"data:{\"type\":\"response.completed\",\n" +
		"data:\"response\":{\"usage\":{\"input_tokens\":11,\"output_tokens\":7,\"total_tokens\":18}}}\n\n" +
		"data:[DONE]\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}
	relayErr, usage := StreamResponsesHandler(c, resp, "gpt-4o", 1)
	if relayErr != nil || usage == nil || usage.PromptTokens != 11 || usage.CompletionTokens != 7 || usage.TotalTokens != 18 {
		t.Fatalf("multiline Responses usage=%+v err=%+v", usage, relayErr)
	}
	if recorder.Body.String() != stream {
		t.Fatalf("unlimited SSE changed: %q", recorder.Body.String())
	}
}

func TestDataOnlyResponsesFallbackUsageCountsText(t *testing.T) {
	c, _ := newOpenAITestContext()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	text := "data only output stays countable"
	stream := "data:{\"type\":\"response.output_text.delta\",\"delta\":\"" + text + "\"}\n\n" +
		"data:[DONE]\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}
	relayErr, usage := StreamResponsesHandler(c, resp, "gpt-4o", 3)
	if relayErr != nil || usage == nil || usage.CompletionTokens != CountTokenText(text, "gpt-4o") {
		t.Fatalf("data-only Responses usage=%+v err=%+v", usage, relayErr)
	}
}

func TestChatStreamAccountsForMultilineDataWithoutSpace(t *testing.T) {
	c, recorder := newOpenAITestContext()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	stream := "data:{\"id\":\"chatcmpl-multiline\",\n" +
		"data:\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"},\"finish_reason\":\"stop\"}],\n" +
		"data:\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7,\"total_tokens\":18}}\n\n" +
		"data:[DONE]\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}
	relayErr, text, usage := StreamHandler(c, resp, relaymode.ChatCompletions)
	if relayErr != nil || text != "hello" || usage == nil || usage.PromptTokens != 11 || usage.CompletionTokens != 7 || usage.TotalTokens != 18 {
		t.Fatalf("multiline Chat text=%q usage=%+v err=%+v", text, usage, relayErr)
	}
	if recorder.Body.String() != stream {
		t.Fatalf("unlimited SSE changed: %q", recorder.Body.String())
	}
}

func TestOpenAIMessagesStreamAccountsForMultilineData(t *testing.T) {
	c, recorder := newOpenAITestContext()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	stream := "event: message_start\n" +
		"data:{\"type\":\"message_start\",\n" +
		"data:\"message\":{\"usage\":{\"input_tokens\":11,\"output_tokens\":0}}}\n\n" +
		"event: message_delta\n" +
		"data:{\"type\":\"message_delta\",\n" +
		"data:\"usage\":{\"output_tokens\":7}}\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}
	usage, relayErr := relayMessagesStreamResponse(c, resp, 1, "claude-sonnet-4-6")
	if relayErr != nil || usage == nil || usage.PromptTokens != 11 || usage.CompletionTokens != 7 || usage.TotalTokens != 18 {
		t.Fatalf("multiline Messages usage=%+v err=%+v", usage, relayErr)
	}
	if recorder.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatal("Messages stream did not disable proxy buffering")
	}
}
