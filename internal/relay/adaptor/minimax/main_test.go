package minimax

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/client"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func TestGetRequestURL(t *testing.T) {
	for _, base := range []struct{ name, url, root string }{
		{"official root", BaseURL, BaseURL},
		{"versioned base", BaseURL + "/v1", BaseURL},
		{"trailing slash", BaseURL + "/v1/", BaseURL},
		{"messages base", BaseURL + "/anthropic", BaseURL},
		{"messages versioned base", BaseURL + "/anthropic/v1/", BaseURL},
		{"proxy prefix", "https://proxy.example/minimax/v1", "https://proxy.example/minimax"},
		{"proxy messages prefix", "https://proxy.example/minimax/anthropic/v1", "https://proxy.example/minimax"},
		{"regional domain", "https://api.minimaxi.com", "https://api.minimaxi.com"},
		{"US domain", "https://api-us.minimax.io", "https://api-us.minimax.io"},
		{"default", "", BaseURL},
	} {
		for mode, path := range map[int]string{
			relaymode.ChatCompletions: "/v1/chat/completions",
			relaymode.Messages:        "/anthropic/v1/messages",
			relaymode.Responses:       "/v1/responses",
		} {
			t.Run(fmt.Sprintf("%s/%d", base.name, mode), func(t *testing.T) {
				got, err := (&Adaptor{}).GetRequestURL(&meta.Meta{Mode: mode, BaseURL: base.url})
				if err != nil || got != base.root+path {
					t.Fatalf("URL=%q err=%v want=%q", got, err, base.root+path)
				}
			})
		}
	}
}

func TestGetRequestURLRejectsUnsupportedRequests(t *testing.T) {
	a := &Adaptor{}
	if _, err := a.GetRequestURL(nil); err == nil {
		t.Fatal("nil metadata accepted")
	}
	for _, mode := range []int{relaymode.ImagesGenerations, relaymode.Embeddings, relaymode.AudioSpeech, relaymode.Realtime} {
		if _, err := a.GetRequestURL(&meta.Meta{Mode: mode}); err == nil {
			t.Errorf("unsupported mode %d accepted", mode)
		}
	}
	for _, base := range []string{"api.minimax.io", "ftp://api.minimax.io", "https://api.minimax.io?key=secret", "https://api.minimax.io/#fragment", "https://user:password@api.minimax.io"} {
		if _, err := a.GetRequestURL(&meta.Meta{Mode: relaymode.Responses, BaseURL: base}); err == nil {
			t.Errorf("invalid URL accepted")
		}
	}
	got, err := a.GetRequestURL(&meta.Meta{Mode: relaymode.ChatCompletions, UpstreamMode: relaymode.Messages})
	if err != nil || got != BaseURL+"/anthropic/v1/messages" {
		t.Fatalf("upstream mode URL=%q err=%v", got, err)
	}
}

func newTestContext(mode int) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("{}"))
	c.Request.Header.Set("Authorization", "Bearer router-client-token")
	c.Request.Header.Set("x-api-key", "router-client-token")
	c.Request.Header.Set("Accept", "text/event-stream")
	return c, recorder
}

func TestRequestHeaderUsesMiniMaxCredential(t *testing.T) {
	for _, mode := range []int{relaymode.ChatCompletions, relaymode.Messages, relaymode.Responses} {
		for _, stream := range []bool{false, true} {
			c, _ := newTestContext(mode)
			req := httptest.NewRequest(http.MethodPost, BaseURL, nil)
			m := &meta.Meta{Mode: mode, IsStream: stream, APIKey: "minimax-upstream-key"}
			if err := (&Adaptor{}).SetupRequestHeader(c, req, m); err != nil {
				t.Fatal(err)
			}
			wantAccept := "application/json"
			if stream {
				wantAccept = "text/event-stream"
			}
			if req.Header.Get("Authorization") != "Bearer minimax-upstream-key" || req.Header.Get("x-api-key") != "" || req.Header.Get("Accept") != wantAccept || req.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("headers=%v", req.Header)
			}
			if mode == relaymode.Messages && req.Header.Get("anthropic-version") != "2023-06-01" {
				t.Fatal("missing default version")
			}
		}
	}
	c, _ := newTestContext(relaymode.Messages)
	c.Request.Header.Set("anthropic-version", "2026-01-01")
	req := httptest.NewRequest(http.MethodPost, BaseURL, nil)
	_ = (&Adaptor{}).SetupRequestHeader(c, req, &meta.Meta{Mode: relaymode.Messages})
	if req.Header.Get("anthropic-version") != "2026-01-01" {
		t.Fatal("client version lost")
	}
}

func TestDoResponseMapsHTTPFailuresBeforeStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, testCase := range []struct {
		name       string
		mode       int
		stream     bool
		status     int
		body       string
		wantStatus int
		wantType   string
	}{
		{
			name:       "native quota error",
			mode:       relaymode.ChatCompletions,
			stream:     true,
			status:     http.StatusTooManyRequests,
			body:       `{"base_resp":{"status_code":1008,"status_msg":"account balance is insufficient"}}`,
			wantStatus: http.StatusPaymentRequired,
			wantType:   "insufficient_quota",
		},
		{
			name:       "responses JSON error",
			mode:       relaymode.Responses,
			status:     http.StatusUnauthorized,
			body:       `{"error":{"message":"invalid key","type":"authentication_error"}}`,
			wantStatus: http.StatusUnauthorized,
			wantType:   "authentication_error",
		},
		{
			name:       "non JSON HTTP error",
			mode:       relaymode.Messages,
			stream:     true,
			status:     http.StatusServiceUnavailable,
			body:       "upstream unavailable",
			wantStatus: http.StatusServiceUnavailable,
			wantType:   "one_api_error",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			c, recorder := newTestContext(testCase.mode)
			resp := &http.Response{StatusCode: testCase.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(testCase.body))}
			_, relayErr := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{
				Mode:            testCase.mode,
				IsStream:        testCase.stream,
				APIKey:          "minimax-upstream-key",
				ActualModelName: "MiniMax-M4",
			})
			if relayErr == nil {
				t.Fatal("DoResponse returned no error for failed upstream HTTP status")
			}
			if relayErr.StatusCode != testCase.wantStatus || relayErr.Error.Type != testCase.wantType {
				t.Fatalf("relay error = (%d, %q), want (%d, %q)", relayErr.StatusCode, relayErr.Error.Type, testCase.wantStatus, testCase.wantType)
			}
			if recorder.Body.Len() != 0 {
				t.Fatalf("upstream error was written as a success response: %q", recorder.Body.String())
			}
		})
	}
}

func TestPrepareRequestBodyPreservesMiniMaxFields(t *testing.T) {
	for _, mode := range []int{relaymode.ChatCompletions, relaymode.Messages, relaymode.Responses} {
		raw := []byte(`{"model":"alias","stream":true,"thinking":{"type":"adaptive"},"output_config":{"effort":"max"},"reasoning":{"effort":"high"},"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"lookup","input":{"n":9007199254740993}}]}],"input":[{"type":"function_call_output","call_id":"call_1","output":"ok"}],"stream_options":{"include_usage":false,"extra":123},"future_field":{"video":"preserved"}}`)
		got, err := prepareRequestBody(raw, &meta.Meta{Mode: mode, ActualModelName: "MiniMax-M4", IsStream: true})
		if err != nil {
			t.Fatal(err)
		}
		var before, after map[string]json.RawMessage
		_ = json.Unmarshal(raw, &before)
		_ = json.Unmarshal(got, &after)
		if string(after["model"]) != `"MiniMax-M4"` {
			t.Fatal("model not mapped")
		}
		delete(before, "model")
		delete(after, "model")
		if mode == relaymode.ChatCompletions {
			var options map[string]any
			_ = json.Unmarshal(after["stream_options"], &options)
			if options["include_usage"] != true || options["extra"] != float64(123) {
				t.Fatalf("stream options=%v", options)
			}
			delete(before, "stream_options")
			delete(after, "stream_options")
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("mode %d lost endpoint fields\nbefore=%s\nafter=%s", mode, raw, got)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{`, `{"stream_options":3}`} {
		if _, err := prepareRequestBody([]byte(raw), &meta.Meta{Mode: relaymode.ChatCompletions, IsStream: true}); err == nil {
			t.Errorf("invalid request accepted: %s", raw)
		}
	}
}

func TestMiniMaxTransportAndResponses(t *testing.T) {
	oldClient := client.HTTPClient
	client.HTTPClient = &http.Client{}
	t.Cleanup(func() { client.HTTPClient = oldClient })
	for _, tt := range []struct {
		name                 string
		mode                 int
		path                 string
		stream               bool
		body                 string
		input, output, cache int
	}{
		{"chat", relaymode.ChatCompletions, "/v1/chat/completions", false, `{"id":"chat_1","choices":[{"message":{"content":"ok","reasoning_content":"thinking","tool_calls":[{"id":"call_1"}]}}],"usage":{"prompt_tokens":172,"completion_tokens":312,"total_tokens":484,"prompt_tokens_details":{"cached_tokens":159}}}`, 172, 312, 159},
		{"messages", relaymode.Messages, "/anthropic/v1/messages", false, `{"id":"msg_1","type":"message","content":[{"type":"thinking","thinking":"thinking"},{"type":"tool_use","id":"call_1","name":"lookup","input":{}}],"usage":{"input_tokens":13,"output_tokens":149,"cache_creation_input_tokens":0,"cache_read_input_tokens":159}}`, 172, 149, 159},
		{"responses", relaymode.Responses, "/v1/responses", false, `{"id":"resp_1","object":"response","output":[{"type":"function_call","name":"lookup","arguments":"{}"}],"usage":{"input_tokens":218,"output_tokens":68,"total_tokens":286,"input_tokens_details":{"cached_tokens":189}}}`, 218, 68, 189},
		{"chat stream", relaymode.ChatCompletions, "/v1/chat/completions", true, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\",\"reasoning_content\":\"thinking\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":172,\"completion_tokens\":312,\"total_tokens\":484,\"prompt_tokens_details\":{\"cached_tokens\":159}}}\n\ndata: [DONE]\n\n", 172, 312, 159},
		{"messages stream", relaymode.Messages, "/anthropic/v1/messages", true, "event: message_start\ndata: {\"message\":{\"usage\":{\"input_tokens\":0,\"output_tokens\":0,\"cache_read_input_tokens\":1366}}}\n\nevent: content_block_delta\ndata: {\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{}\"}}\n\nevent: message_delta\ndata: {\"usage\":{\"input_tokens\":1252,\"output_tokens\":213,\"cache_read_input_tokens\":114,\"cache_creation_input_tokens\":0}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", 1366, 213, 114},
		{"responses stream", relaymode.Responses, "/v1/responses", true, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1408,\"output_tokens\":108,\"total_tokens\":1516,\"input_tokens_details\":{\"cached_tokens\":197}}}}\n\ndata: [DONE]\n\n", 1408, 108, 197},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tt.path || r.Method != http.MethodPost {
					t.Errorf("request=%s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("Authorization") != "Bearer minimax-upstream-key" || r.Header.Get("x-api-key") != "" {
					t.Errorf("upstream credential incorrect")
				}
				var request map[string]any
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if request["model"] != "MiniMax-M4" || request["output_config"] == nil {
					t.Error("model mapping or extension lost")
				}
				if tt.stream && tt.mode == relaymode.ChatCompletions {
					if options, ok := request["stream_options"].(map[string]any); !ok || options["include_usage"] != true {
						t.Error("missing stream usage option")
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if tt.stream {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			c, recorder := newTestContext(tt.mode)
			m := &meta.Meta{Mode: tt.mode, BaseURL: server.URL + "/v1", ActualModelName: "MiniMax-M4", APIKey: "minimax-upstream-key", IsStream: tt.stream}
			a := &Adaptor{}
			a.Init(m)
			resp, err := a.DoRequest(c, m, strings.NewReader(`{"model":"alias","output_config":{"effort":"max"}}`))
			if err != nil {
				t.Fatal(err)
			}
			usage, relayErr := a.DoResponse(c, resp, m)
			if relayErr != nil || usage == nil || usage.PromptTokens != tt.input || usage.CompletionTokens != tt.output || usage.TotalTokens != tt.input+tt.output {
				t.Fatalf("usage=%+v err=%+v", usage, relayErr)
			}
			if usage.PromptTokensDetails == nil {
				t.Fatal("cache usage lost")
			}
			cache := usage.PromptTokensDetails.CachedTokens + usage.PromptTokensDetails.CacheReadTokens
			if cache != tt.cache {
				t.Fatalf("cache=%d want=%d", cache, tt.cache)
			}
			if recorder.Body.String() != tt.body {
				t.Fatalf("endpoint response changed\ngot=%s\nwant=%s", recorder.Body.String(), tt.body)
			}
			if tt.stream && recorder.Header().Get("X-Accel-Buffering") != "no" {
				t.Fatal("proxy buffering enabled")
			}
		})
	}
}

func TestConvertRequestAndUnsupportedOperations(t *testing.T) {
	a := &Adaptor{}
	for _, mode := range []int{relaymode.ChatCompletions, relaymode.Messages, relaymode.Responses} {
		if _, err := a.ConvertRequest(nil, mode, &model.GeneralOpenAIRequest{Stream: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.ConvertRequest(nil, relaymode.ChatCompletions, nil); err == nil {
		t.Fatal("nil request accepted")
	}
	if _, err := a.ConvertRequest(nil, relaymode.Embeddings, &model.GeneralOpenAIRequest{}); err == nil {
		t.Fatal("embeddings accepted")
	}
	if _, err := a.ConvertImageRequest(&model.ImageRequest{}); err == nil {
		t.Fatal("image generation accepted")
	}
	if a.GetChannelName() != "minimax" || len(a.GetModelList()) != 4 {
		t.Fatal("wrong provider metadata")
	}
}
