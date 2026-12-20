package anthropic

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeMessagesStreamAccountsForMultilineData(t *testing.T) {
	c, recorder := newAnthropicPassthroughTestContext()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	stream := "data:{\"type\":\"message_start\",\n" +
		"data:\"message\":{\"usage\":{\"input_tokens\":11,\"output_tokens\":0,\"cache_read_input_tokens\":5}}}\n\n" +
		"data:{\"type\":\"message_delta\",\n" +
		"data:\"usage\":{\"output_tokens\":7}}\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}
	usage, relayErr := relayMessagesStreamResponse(c, resp, "claude-sonnet-4-6")
	if relayErr != nil || usage == nil || usage.PromptTokens != 16 || usage.CompletionTokens != 7 || usage.TotalTokens != 23 {
		t.Fatalf("multiline native Messages usage=%+v err=%+v", usage, relayErr)
	}
	if usage.PromptTokensDetails == nil || usage.PromptTokensDetails.CacheReadTokens != 5 {
		t.Fatalf("multiline native Messages lost cache usage: %+v", usage)
	}
	if recorder.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatal("native Messages stream did not disable proxy buffering")
	}
	if recorder.Body.String() != stream {
		t.Fatalf("unlimited native SSE changed: %q", recorder.Body.String())
	}
}
