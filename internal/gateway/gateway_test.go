package gateway

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/client"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/internal/relay/adaptor/anthropic"
	"github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

const testSharedToken = "router-channel-token-0123456789abcdef"

func TestMain(m *testing.M) {
	logDir, err := os.MkdirTemp("", "router-gateway-test-logs-")
	if err != nil {
		panic(err)
	}
	logger.LogDir = logDir
	exitCode := m.Run()
	_ = os.RemoveAll(logDir)
	os.Exit(exitCode)
}

func TestGatewayAuthenticatesAndReplacesUpstreamCredential(t *testing.T) {
	var receivedBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-api-key"); got != "console-api-key" {
			t.Errorf("upstream x-api-key = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("upstream Authorization leaked: %q", got)
		}
		if got := r.Header.Get("Cookie"); got != "" {
			t.Errorf("upstream Cookie leaked: %q", got)
		}
		if got := r.Header.Get("anthropic-version"); got != "2023-06-01" {
			t.Errorf("anthropic-version = %q", got)
		}
		if got := r.URL.RawQuery; got != "beta=1" {
			t.Errorf("upstream query = %q", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		receivedBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "session=must-not-leak")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"type":"message","id":"msg_test"}`)
	}))
	defer upstream.Close()

	server := newGatewayTestServer(t, upstream.URL)
	request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/messages?beta=1", strings.NewReader(`{"model":"claude-sonnet-4-6","stream":false}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("x-api-key", testSharedToken)
	request.Header.Set("Authorization", "Bearer "+testSharedToken)
	request.Header.Set("Cookie", "session=must-not-forward")
	request.Header.Set("anthropic-version", "2023-06-01")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(body) != `{"type":"message","id":"msg_test"}` {
		t.Fatalf("response status=%d body=%s", response.StatusCode, body)
	}
	if got := response.Header.Get("Set-Cookie"); got != "" {
		t.Fatalf("upstream Set-Cookie leaked: %q", got)
	}
	if receivedBody != `{"model":"claude-sonnet-4-6","stream":false}` {
		t.Fatalf("upstream body = %q", receivedBody)
	}
}

func TestGatewayPreservesAnthropicEventStream(t *testing.T) {
	releaseUpstream := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\"}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-releaseUpstream:
		case <-r.Context().Done():
			return
		case <-time.After(4 * time.Second):
			t.Error("client did not receive first event in time")
			return
		}
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer upstream.Close()

	server := newGatewayTestServer(t, upstream.URL)
	request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/messages", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("x-api-key", testSharedToken)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("response status=%d content-type=%q", response.StatusCode, response.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(response.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "event: message_start\n" {
		t.Fatalf("first streamed line=%q err=%v", line, err)
	}
	close(releaseUpstream)
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rest), "event: message_stop") {
		t.Fatalf("stream did not continue after first event: %q", rest)
	}
}

func TestGatewayRejectsInvalidCredentialsAndUnlistedRoutes(t *testing.T) {
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	server := newGatewayTestServer(t, upstream.URL)

	for _, tc := range []struct {
		name   string
		path   string
		token  string
		status int
	}{
		{name: "missing token", path: "/v1/models", status: http.StatusUnauthorized},
		{name: "wrong token", path: "/v1/models", token: "wrong", status: http.StatusUnauthorized},
		{name: "unsupported route", path: "/v1/messages/batches", token: testSharedToken, status: http.StatusNotFound},
		{name: "unsupported method", path: "/v1/messages", token: testSharedToken, status: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.token != "" {
				request.Header.Set("x-api-key", tc.token)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != tc.status {
				t.Fatalf("status=%d, want %d", response.StatusCode, tc.status)
			}
		})
	}
	if upstreamCalls != 0 {
		t.Fatalf("invalid gateway requests reached upstream %d times", upstreamCalls)
	}

	request, err := http.NewRequest(http.MethodGet, server.URL+"/v1/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+testSharedToken)
	request.Header.Set("Anthropic-Version", "2023-06-01")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK || upstreamCalls != 1 {
		t.Fatalf("bearer fallback status=%d upstream calls=%d", response.StatusCode, upstreamCalls)
	}
}

func TestGatewayHealthIsLocalAndDoesNotRequireUpstreamCall(t *testing.T) {
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
	}))
	defer upstream.Close()
	server := newGatewayTestServer(t, upstream.URL)
	response, err := http.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(body) != `{"status":"ready"}` {
		t.Fatalf("readiness status=%d body=%q", response.StatusCode, body)
	}
	if upstreamCalls != 0 {
		t.Fatalf("health check called upstream %d times", upstreamCalls)
	}
}

func TestGatewayLivenessUsesRouterHealthContract(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	server := newGatewayTestServer(t, upstream.URL)
	response, err := http.Get(server.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(body) != `{"status":"alive"}` {
		t.Fatalf("liveness status=%d body=%q", response.StatusCode, body)
	}
}

func TestGatewayRejectsUpstreamRedirects(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://attacker.example/collect", http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	server := newGatewayTestServer(t, upstream.URL)

	request, err := http.NewRequest(http.MethodGet, server.URL+"/v1/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("x-api-key", testSharedToken)
	request.Header.Set("Anthropic-Version", "2023-06-01")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("redirect status=%d, want %d", response.StatusCode, http.StatusBadGateway)
	}
	if got := response.Header.Get("Location"); got != "" {
		t.Fatalf("redirect location leaked to caller: %q", got)
	}
}

func TestGatewayRequiresLoopbackListenerAndSafeUpstreamURL(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.GatewayConfig
	}{
		{name: "public listener", cfg: config.GatewayConfig{ListenAddress: "0.0.0.0", Port: 18765, UpstreamBaseURL: "https://api.anthropic.com", UpstreamAPIKey: "console", SharedToken: testSharedToken}},
		{name: "remote HTTP upstream", cfg: config.GatewayConfig{ListenAddress: "127.0.0.1", Port: 18765, UpstreamBaseURL: "http://api.anthropic.com", UpstreamAPIKey: "console", SharedToken: testSharedToken}},
		{name: "upstream user info", cfg: config.GatewayConfig{ListenAddress: "127.0.0.1", Port: 18765, UpstreamBaseURL: "https://user:pass@api.anthropic.com", UpstreamAPIKey: "console", SharedToken: testSharedToken}},
		{name: "same credentials", cfg: config.GatewayConfig{ListenAddress: "127.0.0.1", Port: 18765, UpstreamBaseURL: "https://api.anthropic.com", UpstreamAPIKey: testSharedToken, SharedToken: testSharedToken}},
		{name: "same credentials with whitespace", cfg: config.GatewayConfig{ListenAddress: "127.0.0.1", Port: 18765, UpstreamBaseURL: "https://api.anthropic.com", UpstreamAPIKey: testSharedToken, SharedToken: " " + testSharedToken + " "}},
		{name: "weak shared token", cfg: config.GatewayConfig{ListenAddress: "127.0.0.1", Port: 18765, UpstreamBaseURL: "https://api.anthropic.com", UpstreamAPIKey: "console", SharedToken: "too-short"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewHandler(tc.cfg); err == nil {
				t.Fatal("NewHandler succeeded with an unsafe configuration")
			}
		})
	}
}

func newGatewayTestServer(t *testing.T, upstreamURL string) *httptest.Server {
	t.Helper()
	handler, err := NewHandler(config.GatewayConfig{
		ListenAddress:   "127.0.0.1",
		Port:            18765,
		UpstreamBaseURL: upstreamURL,
		UpstreamAPIKey:  "console-api-key",
		SharedToken:     testSharedToken,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func TestGatewayCancelsUpstreamWhenClientStopsReading(t *testing.T) {
	canceled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-time.After(5 * time.Second):
			t.Error("upstream request continued after client disconnected")
		}
	}))
	defer upstream.Close()
	server := newGatewayTestServer(t, upstream.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/messages", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", testSharedToken)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if line, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil || line != "event: message_start\n" {
		t.Fatalf("stream did not start: %q, %v", line, err)
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not reach upstream")
	}
}

func TestGatewayPassesRateLimitAndRecoversWithoutReplaying(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages/count_tokens" {
			t.Errorf("unexpected upstream path %q", r.URL.Path)
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "rate limited")
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	server := newGatewayTestServer(t, upstream.URL)
	for i, want := range []int{http.StatusTooManyRequests, http.StatusOK} {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/messages/count_tokens", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Api-Key", testSharedToken)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != want || calls.Load() != int32(i+1) {
			t.Fatalf("status=%d calls=%d err=%v", resp.StatusCode, calls.Load(), err)
		}
		if i == 0 && (string(body) != "rate limited" || resp.Header.Get("Retry-After") != "3") {
			t.Fatalf("rate-limit response changed: %q, %v", body, resp.Header)
		}
	}
}

func TestGatewayWithRouterAnthropicAdaptor(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("X-Api-Key") != "console-api-key" || r.Header.Get("Anthropic-Version") != "2023-06-01" {
			t.Error("incorrect upstream route or headers")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"usage\":{\"input_tokens\":11,\"output_tokens\":0}}}\n\n")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer upstream.Close()
	server := newGatewayTestServer(t, upstream.URL)
	original := client.HTTPClient
	client.HTTPClient = server.Client()
	t.Cleanup(func() { client.HTTPClient = original })
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	const requestBody = `{"model":"claude-test","stream":true,"messages":[{"role":"user","content":"test"}],"max_tokens":8}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(requestBody))
	c.Request.Header.Set("Content-Type", "application/json")
	m := &meta.Meta{BaseURL: server.URL, APIKey: testSharedToken, Mode: relaymode.Messages, ChannelProtocol: channel.Anthropic, IsStream: true}
	a := &anthropic.Adaptor{}
	resp, err := a.DoRequest(c, m, strings.NewReader(requestBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	usage, problem := a.DoResponse(c, resp, m)
	if problem != nil || usage == nil || usage.PromptTokens != 11 || usage.CompletionTokens != 7 || usage.TotalTokens != 18 || !strings.Contains(recorder.Body.String(), "event: message_stop") {
		t.Fatalf("gateway relay usage=%+v problem=%+v body=%q", usage, problem, recorder.Body.String())
	}
}

func TestGatewayRoutesAndReplacesCredentialsForAllProviders(t *testing.T) {
	providers := []struct {
		name       string
		group      string
		path       string
		method     string
		credential string
		header     string
	}{
		{name: "anthropic messages", group: "anthropic", path: "/v1/messages", method: http.MethodPost, credential: "anthropic-upstream-key", header: "X-Api-Key"},
		{name: "anthropic models", group: "anthropic", path: "/v1/models", method: http.MethodGet, credential: "anthropic-upstream-key", header: "X-Api-Key"},
		{name: "openai responses", group: "openai", path: "/v1/responses", method: http.MethodPost, credential: "openai-upstream-key", header: "Authorization"},
		{name: "openai response input items", group: "openai", path: "/v1/responses/resp_test/input_items", method: http.MethodGet, credential: "openai-upstream-key", header: "Authorization"},
		{name: "openai chat completions", group: "openai", path: "/v1/chat/completions", method: http.MethodPost, credential: "openai-upstream-key", header: "Authorization"},
		{name: "openai models", group: "openai", path: "/v1/models", method: http.MethodGet, credential: "openai-upstream-key", header: "Authorization"},
		{name: "gemini generate content", group: "gemini", path: "/v1beta/models/gemini-test:generateContent", method: http.MethodPost, credential: "gemini-upstream-key", header: "X-Goog-Api-Key"},
		{name: "gemini models", group: "gemini", path: "/v1beta/models", method: http.MethodGet, credential: "gemini-upstream-key", header: "X-Goog-Api-Key"},
		{name: "gemini v1 models", group: "gemini", path: "/v1/models", method: http.MethodGet, credential: "gemini-upstream-key", header: "X-Goog-Api-Key"},
		{name: "gemini openai compatible", group: "gemini", path: "/v1beta/openai/chat/completions", method: http.MethodPost, credential: "gemini-upstream-key", header: "X-Goog-Api-Key"},
	}
	upstreamURLs := make(map[string]string)
	for _, group := range []string{"anthropic", "openai", "gemini"} {
		group := group
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var matched *struct {
				name, path, method, credential, header string
			}
			for i := range providers {
				provider := &providers[i]
				if provider.group == group && r.Method == provider.method && r.URL.Path == provider.path {
					matched = &struct {
						name, path, method, credential, header string
					}{provider.name, provider.path, provider.method, provider.credential, provider.header}
					break
				}
			}
			if matched == nil {
				t.Errorf("%s upstream received unexpected route %s %s", group, r.Method, r.URL.Path)
			} else {
				wantCredential := matched.credential
				if matched.header == "Authorization" {
					wantCredential = "Bearer " + wantCredential
				}
				if got := r.Header.Get(matched.header); got != wantCredential {
					t.Errorf("%s upstream credential %s = %q, want %q", matched.name, matched.header, got, wantCredential)
				}
			}
			for _, leakedHeader := range []string{"Cookie", "X-Forwarded-For", "Proxy-Authorization"} {
				if got := r.Header.Get(leakedHeader); got != "" {
					t.Errorf("%s leaked %s=%q", group, leakedHeader, got)
				}
			}
			if group != "openai" && r.Header.Get("Authorization") != "" {
				t.Errorf("%s received unexpected Authorization=%q", group, r.Header.Get("Authorization"))
			}
			if group != "anthropic" && r.Header.Get("X-Api-Key") != "" {
				t.Errorf("%s received unexpected X-Api-Key=%q", group, r.Header.Get("X-Api-Key"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		}))
		upstreamURLs[group] = upstream.URL
		t.Cleanup(upstream.Close)
	}

	config := config.GatewayConfig{
		ListenAddress:   "127.0.0.1",
		Port:            18765,
		UpstreamBaseURL: upstreamURLs["anthropic"],
		UpstreamAPIKey:  "anthropic-upstream-key",
		OpenAIBaseURL:   upstreamURLs["openai"],
		OpenAIAPIKey:    "openai-upstream-key",
		GeminiBaseURL:   upstreamURLs["gemini"],
		GeminiAPIKey:    "gemini-upstream-key",
		SharedToken:     testSharedToken,
	}
	handler, err := NewHandler(config)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	for _, provider := range providers {
		t.Run(provider.name, func(t *testing.T) {
			request, err := http.NewRequest(provider.method, server.URL+provider.path, strings.NewReader(`{"model":"test"}`))
			if err != nil {
				t.Fatal(err)
			}
			switch provider.group {
			case "anthropic":
				request.Header.Set("X-Api-Key", testSharedToken)
				request.Header.Set("Authorization", "Bearer client-supplied-stale-key")
				request.Header.Set("X-Goog-Api-Key", "client-supplied-stale-key")
			case "openai":
				request.Header.Set("Authorization", "Bearer "+testSharedToken)
				request.Header.Set("X-Goog-Api-Key", "client-supplied-stale-key")
			case "gemini":
				if strings.HasPrefix(provider.path, "/v1beta/openai/") {
					request.Header.Set("Authorization", "Bearer "+testSharedToken)
					request.Header.Set("X-Goog-Api-Key", "client-supplied-stale-key")
				} else {
					request.Header.Set("X-Goog-Api-Key", testSharedToken)
				}
			}
			request.Header.Set("Cookie", "session=must-not-forward")
			request.Header.Set("X-Forwarded-For", "192.0.2.1")
			if strings.HasPrefix(provider.name, "anthropic") {
				request.Header.Set("Anthropic-Version", "2023-06-01")
			}
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
				t.Fatalf("response status=%d body=%q err=%v", response.StatusCode, body, err)
			}
		})
	}
}

func TestGatewayRejectsUnlistedAndUnconfiguredProviderRoutes(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("unsupported or unconfigured route reached upstream")
	}))
	defer upstream.Close()
	handler, err := NewHandler(config.GatewayConfig{
		ListenAddress: "127.0.0.1",
		Port:          18765,
		OpenAIBaseURL: upstream.URL,
		OpenAIAPIKey:  "openai-upstream-key",
		GeminiBaseURL: upstream.URL,
		SharedToken:   testSharedToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	for _, tc := range []struct {
		path   string
		header string
		status int
	}{
		{path: "/v1/files", status: http.StatusNotFound},
		{path: "/v1beta/models/gemini-test:customMethod", status: http.StatusNotFound},
		{path: "/v1/messages", status: http.StatusServiceUnavailable},
	} {
		request, err := http.NewRequest(http.MethodPost, server.URL+tc.path, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("X-Api-Key", testSharedToken)
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Errorf("%s status=%d, want %d", tc.path, response.StatusCode, tc.status)
		}
	}
}
