package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/internal/relay/responsestate"
	"github.com/yeying-community/router/internal/testutil"
)

func newOpenAITestContext() (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	return ctx, recorder
}

func TestRelayResponsesResponseSkipsUpstreamCORSHeaders(t *testing.T) {
	ctx, recorder := newOpenAITestContext()
	ctx.Set(ctxkey.ChannelId, "channel-1")
	testutil.UseRedis(t)
	recorder.Header().Set("Access-Control-Allow-Origin", "http://localhost:3020")
	recorder.Header().Set("Access-Control-Allow-Credentials", "true")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Access-Control-Allow-Origin":      []string{"*"},
			"Access-Control-Allow-Credentials": []string{"true"},
			"X-Upstream":                       []string{"ok"},
		},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"resp_123",
			"object":"response",
			"model":"gpt-5.4",
			"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}
		}`)),
	}

	usage, relayErr := relayResponsesResponse(ctx, resp)
	if relayErr != nil {
		t.Fatalf("relayResponsesResponse returned error: %+v", relayErr)
	}
	if usage == nil || usage.TotalTokens != 15 {
		t.Fatalf("unexpected usage: %#v", usage)
	}
	if usage.ImageGenerationCalls != 0 {
		t.Fatalf("unexpected image generation calls: %#v", usage)
	}
	allowOriginValues := recorder.Header().Values("Access-Control-Allow-Origin")
	if len(allowOriginValues) != 1 || allowOriginValues[0] != "http://localhost:3020" {
		t.Fatalf("expected CORS allow-origin header to remain middleware value, got %#v", allowOriginValues)
	}
	if recorder.Header().Get("X-Upstream") != "ok" {
		t.Fatalf("expected non-CORS upstream headers to remain copied, got %q", recorder.Header().Get("X-Upstream"))
	}
	if channelID, _, err := responsestate.LookupRoutes(context.Background(), []string{"resp_123"}); err != nil || channelID != "channel-1" {
		t.Fatalf("response route = (%q, %v), want (channel-1, nil)", channelID, err)
	}
}

func TestStreamResponsesHandlerStoresResponseRoute(t *testing.T) {
	ctx, _ := newOpenAITestContext()
	ctx.Set(ctxkey.ChannelId, "channel-stream")
	testutil.UseRedis(t)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body: io.NopCloser(strings.NewReader("event: response.completed\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream\",\"usage\":{\"input_tokens\":1,\"output_tokens\":2,\"total_tokens\":3}}}\n\n" +
			"data: [DONE]\n\n")),
	}

	usageErr, usage := StreamResponsesHandler(ctx, resp, "gpt-5.4", 1)
	if usageErr != nil {
		t.Fatalf("StreamResponsesHandler returned error: %+v", usageErr)
	}
	if usage == nil || usage.TotalTokens != 3 {
		t.Fatalf("unexpected usage: %#v", usage)
	}
	if channelID, _, err := responsestate.LookupRoutes(context.Background(), []string{"resp_stream"}); err != nil || channelID != "channel-stream" {
		t.Fatalf("response route = (%q, %v), want (channel-stream, nil)", channelID, err)
	}
}

func TestRelayResponsesResponseCapturesImageGenerationCalls(t *testing.T) {
	ctx, _ := newOpenAITestContext()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"resp_img_2",
			"object":"response",
			"model":"gpt-5",
			"output":[{"type":"image_generation_call"}],
			"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}
		}`)),
	}

	usage, relayErr := relayResponsesResponse(ctx, resp)
	if relayErr != nil {
		t.Fatalf("relayResponsesResponse returned error: %+v", relayErr)
	}
	if usage == nil || usage.ImageGenerationCalls != 1 {
		t.Fatalf("unexpected image generation calls: %#v", usage)
	}
}

func TestRelayResponsesResponseCapturesPromptTokenDetails(t *testing.T) {
	ctx, _ := newOpenAITestContext()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"resp_cache",
			"object":"response",
			"model":"gpt-5.4",
			"usage":{
				"input_tokens":100,
				"output_tokens":20,
				"total_tokens":120,
				"input_tokens_details":{"cached_tokens":40}
			}
		}`)),
	}

	usage, relayErr := relayResponsesResponse(ctx, resp)
	if relayErr != nil {
		t.Fatalf("relayResponsesResponse returned error: %+v", relayErr)
	}
	if usage == nil || usage.PromptTokensDetails == nil {
		t.Fatalf("usage prompt details missing: %#v", usage)
	}
	if usage.PromptTokensDetails.CachedTokens != 40 {
		t.Fatalf("CachedTokens = %d, want 40", usage.PromptTokensDetails.CachedTokens)
	}
}

func TestRelayResponsesResponseCapturesProviderCompatibleCacheFields(t *testing.T) {
	ctx, _ := newOpenAITestContext()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body: io.NopCloser(strings.NewReader(`{
			"usage":{
				"input_tokens":100,
				"output_tokens":20,
				"total_tokens":120,
				"prompt_tokens_details":{"cached_tokens":30}
			}
		}`)),
	}
	usage, relayErr := relayResponsesResponse(ctx, resp)
	if relayErr != nil {
		t.Fatalf("relayResponsesResponse returned error: %+v", relayErr)
	}
	if usage == nil || usage.PromptTokensDetails == nil || usage.PromptTokensDetails.CachedTokens != 30 {
		t.Fatalf("unexpected compatible cache usage: %#v", usage)
	}
}

func TestRelayMessagesResponseSkipsUpstreamCORSHeaders(t *testing.T) {
	ctx, recorder := newOpenAITestContext()
	recorder.Header().Set("Access-Control-Allow-Origin", "http://localhost:3020")
	recorder.Header().Set("Access-Control-Allow-Credentials", "true")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Access-Control-Allow-Origin":      []string{"*"},
			"Access-Control-Allow-Credentials": []string{"true"},
			"X-Upstream":                       []string{"ok"},
		},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"msg_123",
			"type":"message",
			"role":"assistant",
			"content":[{"type":"text","text":"hello"}],
			"usage":{"input_tokens":10,"output_tokens":5}
		}`)),
	}

	usage, relayErr := relayMessagesResponse(ctx, resp, 10, "claude-sonnet-4-6")
	if relayErr != nil {
		t.Fatalf("relayMessagesResponse returned error: %+v", relayErr)
	}
	if usage == nil || usage.TotalTokens != 15 {
		t.Fatalf("unexpected usage: %#v", usage)
	}
	allowOriginValues := recorder.Header().Values("Access-Control-Allow-Origin")
	if len(allowOriginValues) != 1 || allowOriginValues[0] != "http://localhost:3020" {
		t.Fatalf("expected CORS allow-origin header to remain middleware value, got %#v", allowOriginValues)
	}
	if recorder.Header().Get("X-Upstream") != "ok" {
		t.Fatalf("expected non-CORS upstream headers to remain copied, got %q", recorder.Header().Get("X-Upstream"))
	}
}

func TestRelayMessagesResponseCapturesCacheReadAndCreationTokens(t *testing.T) {
	ctx, _ := newOpenAITestContext()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"msg_cache",
			"type":"message",
			"role":"assistant",
			"content":[{"type":"text","text":"hello"}],
			"usage":{
				"input_tokens":100,
				"output_tokens":20,
				"cache_read_input_tokens":30,
				"cache_creation_input_tokens":10
			}
		}`)),
	}

	usage, relayErr := relayMessagesResponse(ctx, resp, 100, "claude-sonnet-4-6")
	if relayErr != nil {
		t.Fatalf("relayMessagesResponse returned error: %+v", relayErr)
	}
	if usage == nil || usage.PromptTokensDetails == nil {
		t.Fatalf("usage prompt details missing: %#v", usage)
	}
	if usage.PromptTokensDetails.CacheReadTokens != 30 {
		t.Fatalf("CacheReadTokens = %d, want 30", usage.PromptTokensDetails.CacheReadTokens)
	}
	if usage.PromptTokensDetails.CacheCreationTokens != 10 {
		t.Fatalf("CacheCreationTokens = %d, want 10", usage.PromptTokensDetails.CacheCreationTokens)
	}
}
