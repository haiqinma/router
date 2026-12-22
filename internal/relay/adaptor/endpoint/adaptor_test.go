package endpoint

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/client"
	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/meta"
)

func TestAdaptorGetRequestURLExpandsModelAndUsesBindingPath(t *testing.T) {
	a := New(adminmodel.ChannelEndpointAdapterChatCompletions)
	m := &meta.Meta{
		BaseURL:             "https://provider.example/api",
		UpstreamRequestPath: "/models/{model}/chat",
		ActualModelName:     "model/x",
	}
	got, err := a.GetRequestURL(m)
	if err != nil {
		t.Fatalf("GetRequestURL returned error: %v", err)
	}
	if got != "https://provider.example/api/models/model%2Fx/chat" {
		t.Fatalf("GetRequestURL = %q", got)
	}
}

func TestAdaptorGetRequestURLDoesNotDuplicateVersionPath(t *testing.T) {
	a := New(adminmodel.ChannelEndpointAdapterResponses)
	m := &meta.Meta{BaseURL: "https://provider.example/v1", UpstreamRequestPath: "/v1/responses"}
	got, err := a.GetRequestURL(m)
	if err != nil {
		t.Fatalf("GetRequestURL returned error: %v", err)
	}
	if got != "https://provider.example/v1/responses" {
		t.Fatalf("GetRequestURL = %q", got)
	}
}

func TestGeminiEndpointAdapterUsesNativeDefaultURL(t *testing.T) {
	a := New(adminmodel.ChannelEndpointAdapterGeminiContent)
	m := &meta.Meta{
		BaseURL:             "https://generativelanguage.googleapis.com",
		UpstreamMode:        1,
		UpstreamRequestPath: "/v1/chat/completions",
		ActualModelName:     "gemini-2.5-flash",
	}
	got, err := a.GetRequestURL(m)
	if err != nil {
		t.Fatalf("GetRequestURL returned error: %v", err)
	}
	if !strings.Contains(got, "/models/gemini-2.5-flash:generateContent") {
		t.Fatalf("GetRequestURL = %q, want native Gemini generateContent path", got)
	}
}

func TestAdaptorSetupRequestHeaderUsesConfiguredAuthAndHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	a := New(adminmodel.ChannelEndpointAdapterChatCompletions)
	m := &meta.Meta{
		APIKey:              "secret",
		EndpointAuthMode:    adminmodel.ChannelEndpointAuthModeXAPIKey,
		EndpointHeadersJSON: `{"HTTP-Referer":"https://router.example","X-Provider":"aggregate"}`,
	}
	req := httptest.NewRequest(http.MethodPost, "https://provider.example/v1/chat", nil)
	if err := a.SetupRequestHeader(c, req, m); err != nil {
		t.Fatalf("SetupRequestHeader returned error: %v", err)
	}
	if req.Header.Get("x-api-key") != "secret" || req.Header.Get("Authorization") != "" {
		t.Fatalf("unexpected auth headers: %#v", req.Header)
	}
	if req.Header.Get("HTTP-Referer") != "https://router.example" || req.Header.Get("X-Provider") != "aggregate" {
		t.Fatalf("configured headers were not applied: %#v", req.Header)
	}
}

func TestApplyParametersOverridesConfiguredProviderFields(t *testing.T) {
	m := &meta.Meta{EndpointParametersJSON: `{"provider":"deepseek","include_usage":true}`}
	got, err := ApplyParameters(m, []byte(`{"model":"deepseek-chat","provider":"other"}`))
	if err != nil {
		t.Fatalf("ApplyParameters returned error: %v", err)
	}
	if string(got) != `{"include_usage":true,"model":"deepseek-chat","provider":"deepseek"}` {
		t.Fatalf("ApplyParameters = %s", got)
	}
}

func TestAdaptorDoRequestUsesBindingURLAndAuth(t *testing.T) {
	client.Init()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/provider/chat" {
			t.Errorf("request path = %q", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "secret" {
			t.Errorf("x-api-key = %q", r.Header.Get("x-api-key"))
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"model":"aggregate-model"}` {
			t.Errorf("request body = %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	m := &meta.Meta{
		BaseURL:             server.URL,
		UpstreamRequestPath: "/provider/chat",
		ActualModelName:     "aggregate-model",
		APIKey:              "secret",
		EndpointAuthMode:    adminmodel.ChannelEndpointAuthModeXAPIKey,
		EndpointAdapter:     adminmodel.ChannelEndpointAdapterChatCompletions,
	}
	a := New(adminmodel.ChannelEndpointAdapterChatCompletions)
	a.Init(m)
	resp, err := a.DoRequest(c, m, bytes.NewBufferString(`{"model":"aggregate-model"}`))
	if err != nil {
		t.Fatalf("DoRequest returned error: %v", err)
	}
	if resp == nil {
		t.Fatal("DoRequest returned nil response")
	}
	_ = resp.Body.Close()
}

func TestApplyParametersPreservesJSONPrecision(t *testing.T) {
	m := &meta.Meta{EndpointParametersJSON: `{"seed":9007199254740997}`}
	got, err := ApplyParameters(m, []byte(`{"model":"logical","seed":1,"request_id":9007199254740999}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"model":"logical","request_id":9007199254740999,"seed":9007199254740997}` {
		t.Fatalf("parameters changed integer precision: %s", got)
	}
}

func TestApplyParametersRejectsRouterControlledFieldsAtRuntime(t *testing.T) {
	for _, parameters := range []string{`{"model":"other"}`, `{"stream":false}`, `{"stream_options":{"include_usage":false}}`, `[]`, `null`} {
		if _, err := ApplyParameters(&meta.Meta{EndpointParametersJSON: parameters}, []byte(`{"model":"logical","stream":true}`)); err == nil {
			t.Errorf("accepted parameters %s", parameters)
		}
	}
}

func TestGeminiEndpointAdapterPreservesExplicitRouterLikePath(t *testing.T) {
	a := New(adminmodel.ChannelEndpointAdapterGeminiContent)
	m := &meta.Meta{BaseURL: "https://gateway.example", ActualModelName: "gemini-model", UpstreamRequestPath: "/v1/chat/completions", EndpointUpstreamPath: "/v1/chat/completions"}
	got, err := a.GetRequestURL(m)
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://gateway.example/v1/chat/completions" {
		t.Fatalf("explicit path replaced with default: %s", got)
	}
}

func TestEndpointHeaderValidationRunsBeforeHTTPCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	a := New(adminmodel.ChannelEndpointAdapterChatCompletions)
	for _, headers := range []string{`{"Authorization":"injected"}`, `{"X-Test":null}`, `{"Accept":"application/json"}`, `{"X-Test":"bad\r\n"}`} {
		req := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/chat/completions", nil)
		if err := a.SetupRequestHeader(c, req, &meta.Meta{APIKey: "secret", EndpointHeadersJSON: headers}); err == nil {
			t.Errorf("accepted headers %s", headers)
		}
	}
}
