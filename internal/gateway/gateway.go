package gateway

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/logger"
)

const maxRequestHeaderBytes = 1 << 20

func NewHandler(cfg config.GatewayConfig) (http.Handler, error) {
	targets, err := cfg.NormalizeUpstreams()
	if err != nil {
		return nil, err
	}
	return newHandler(cfg, targets), nil
}

func newHandler(cfg config.GatewayConfig, targets map[config.GatewayProvider]*url.URL) http.Handler {
	proxies := make(map[config.GatewayProvider]*httputil.ReverseProxy, len(targets))
	for provider, target := range targets {
		proxies[provider] = newProviderProxy(provider, target, upstreamKey(cfg, provider))
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", writeLiveness)
	mux.HandleFunc("GET /readyz", writeReadiness)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		provider, allowed := providerForRoute(r)
		if !allowed {
			writeProviderError(w, providerForPath(r.URL.Path), http.StatusNotFound, "not_found_error", "gateway route not found")
			return
		}
		if !authorized(r, provider, cfg.SharedToken) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="router-gateway"`)
			writeProviderError(w, provider, http.StatusUnauthorized, "authentication_error", "invalid gateway credentials")
			return
		}
		proxy := proxies[provider]
		if proxy == nil {
			writeProviderError(w, provider, http.StatusServiceUnavailable, "api_error", "gateway provider is not configured")
			return
		}
		proxy.ServeHTTP(w, r)
	})
	return mux
}

func newProviderProxy(provider config.GatewayProvider, target *url.URL, apiKey string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(proxyRequest *httputil.ProxyRequest) {
			proxyRequest.SetURL(target)
			proxyRequest.Out.Host = target.Host
			for _, header := range []string{
				"Authorization", "Proxy-Authorization", "X-Api-Key", "Api-Key", "Cookie",
				"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto",
				"X-Goog-Api-Key",
			} {
				proxyRequest.Out.Header.Del(header)
			}
			switch provider {
			case config.GatewayProviderAnthropic:
				proxyRequest.Out.Header.Set("x-api-key", apiKey)
			case config.GatewayProviderOpenAI:
				proxyRequest.Out.Header.Set("Authorization", "Bearer "+apiKey)
			case config.GatewayProviderGemini:
				proxyRequest.Out.Header.Set("x-goog-api-key", apiKey)
			}
		},
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
			// Provider inference requests may take several minutes before the first
			// streamed event, especially with large prompts and reasoning models.
			ResponseHeaderTimeout: 0,
			ExpectContinueTimeout: 1 * time.Second,
		},
		FlushInterval: -1,
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			response.Header.Del("Set-Cookie2")
			// Do not let the downstream Router follow an upstream redirect while
			// carrying a provider credential to a different host.
			if response.StatusCode >= 300 && response.StatusCode < 400 && response.StatusCode != http.StatusNotModified {
				return errors.New("upstream redirects are not supported")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			logger.SysWarnf("[gateway] upstream request failed provider=%s method=%s path=%s", provider, r.Method, r.URL.Path)
			writeProviderError(w, provider, http.StatusBadGateway, "api_error", "upstream service is temporarily unavailable")
		},
	}
}

func upstreamKey(cfg config.GatewayConfig, provider config.GatewayProvider) string {
	switch provider {
	case config.GatewayProviderAnthropic:
		return cfg.UpstreamAPIKey
	case config.GatewayProviderOpenAI:
		return cfg.OpenAIAPIKey
	case config.GatewayProviderGemini:
		return cfg.GeminiAPIKey
	default:
		return ""
	}
}

func Run(cfg config.GatewayConfig) error {
	targets, err := cfg.NormalizeUpstreams()
	if err != nil {
		return err
	}
	handler := newHandler(cfg, targets)
	address := net.JoinHostPort(cfg.ListenAddress, fmt.Sprintf("%d", cfg.Port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen for gateway on %s failed: %w", address, err)
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    maxRequestHeaderBytes,
	}
	logger.SysLogf("starting multi-provider API gateway on %s", address)

	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.Serve(listener)
	}()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			_ = server.Close()
			return fmt.Errorf("gateway graceful shutdown failed: %w", err)
		}
		return nil
	}
}

func providerForPath(path string) config.GatewayProvider {
	switch {
	case strings.HasPrefix(path, "/v1/messages"):
		return config.GatewayProviderAnthropic
	case strings.HasPrefix(path, "/v1beta/models") || strings.HasPrefix(path, "/v1beta/openai/"):
		return config.GatewayProviderGemini
	case strings.HasPrefix(path, "/v1/"):
		return config.GatewayProviderOpenAI
	default:
		return config.GatewayProviderAnthropic
	}
}
func providerForRoute(r *http.Request) (config.GatewayProvider, bool) {
	method, path := r.Method, r.URL.Path
	if strings.Contains(path, "\\") || strings.Contains(path, "//") {
		return providerForPath(path), false
	}
	if path == "/v1/models" || strings.HasPrefix(path, "/v1/models/") {
		if strings.TrimSpace(r.Header.Get("Anthropic-Version")) != "" {
			return config.GatewayProviderAnthropic, method == http.MethodGet
		}
		if bearerToken(r) != "" {
			return config.GatewayProviderOpenAI, method == http.MethodGet &&
				(path == "/v1/models" || singlePathResource(path, "/v1/models/"))
		}
		if strings.TrimSpace(r.Header.Get("X-Goog-Api-Key")) != "" || strings.Contains(strings.TrimPrefix(path, "/v1/models/"), ":") {
			if path == "/v1/models" {
				return config.GatewayProviderGemini, method == http.MethodGet
			}
			return config.GatewayProviderGemini, allowedGeminiModelRoute(method, strings.TrimPrefix(path, "/v1/models/"))
		}
	}
	switch {
	case path == "/v1/messages" || path == "/v1/messages/count_tokens":
		return config.GatewayProviderAnthropic, method == http.MethodPost
	case path == "/v1/chat/completions" || path == "/v1/responses" || path == "/v1/completions" ||
		path == "/v1/embeddings" || path == "/v1/moderations" || path == "/v1/images/generations" ||
		path == "/v1/images/edits" || path == "/v1/audio/transcriptions" ||
		path == "/v1/audio/translations" || path == "/v1/audio/speech":
		return config.GatewayProviderOpenAI, method == http.MethodPost
	case path == "/v1/models":
		return config.GatewayProviderOpenAI, method == http.MethodGet
	case singlePathResource(path, "/v1/models/"):
		return config.GatewayProviderOpenAI, method == http.MethodGet
	case path == "/v1/responses/" || strings.HasPrefix(path, "/v1/responses/"):
		return config.GatewayProviderOpenAI, allowedOpenAIResponseResource(method, strings.TrimPrefix(path, "/v1/responses/"))
	case path == "/v1beta/models":
		return config.GatewayProviderGemini, method == http.MethodGet
	case strings.HasPrefix(path, "/v1beta/models/"):
		return config.GatewayProviderGemini, allowedGeminiModelRoute(method, strings.TrimPrefix(path, "/v1beta/models/"))
	case path == "/v1beta/openai/models":
		return config.GatewayProviderGemini, method == http.MethodGet
	case path == "/v1beta/openai/chat/completions" || path == "/v1beta/openai/embeddings":
		return config.GatewayProviderGemini, method == http.MethodPost
	default:
		return providerForPath(path), false
	}
}

func singlePathResource(path, prefix string) bool {
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	resource := strings.TrimPrefix(path, prefix)
	return resource != "" && !strings.Contains(resource, "/")
}

func allowedOpenAIResponseResource(method, resource string) bool {
	parts := strings.Split(resource, "/")
	if len(parts) == 1 && parts[0] != "" {
		return method == http.MethodGet || method == http.MethodDelete
	}
	if len(parts) != 2 || parts[0] == "" {
		return false
	}
	return parts[1] == "cancel" && method == http.MethodPost ||
		parts[1] == "input_items" && method == http.MethodGet
}

func allowedGeminiModelRoute(method, resource string) bool {
	if method == http.MethodGet && resource != "" && !strings.Contains(resource, "/") && !strings.Contains(resource, ":") {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	modelName, action, found := strings.Cut(resource, ":")
	if !found || modelName == "" || strings.Contains(modelName, "/") || strings.Contains(action, "/") {
		return false
	}
	switch action {
	case "generateContent", "streamGenerateContent", "embedContent", "batchEmbedContents", "countTokens":
		return true
	default:
		return false
	}
}

func authorized(r *http.Request, provider config.GatewayProvider, expected string) bool {
	var token string
	switch provider {
	case config.GatewayProviderAnthropic:
		token = strings.TrimSpace(r.Header.Get("x-api-key"))
		if token == "" {
			token = bearerToken(r)
		}
	case config.GatewayProviderOpenAI:
		token = bearerToken(r)
	case config.GatewayProviderGemini:
		if strings.HasPrefix(r.URL.Path, "/v1beta/openai/") {
			token = bearerToken(r)
		} else {
			token = strings.TrimSpace(r.Header.Get("x-goog-api-key"))
		}
	}
	return token != "" && len(token) == len(expected) && subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

func bearerToken(r *http.Request) string {
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authorization) >= len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
		return strings.TrimSpace(authorization[len("Bearer "):])
	}
	return ""
}

func writeLiveness(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"alive"}`))
}

func writeReadiness(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ready"}`))
}

func writeProviderError(w http.ResponseWriter, provider config.GatewayProvider, status int, errorType, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	switch provider {
	case config.GatewayProviderOpenAI:
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"message": message, "type": errorType, "param": nil, "code": nil,
		}})
	case config.GatewayProviderGemini:
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"code": status, "message": message, "status": geminiErrorStatus(status),
		}})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":  "error",
			"error": map[string]string{"type": errorType, "message": message},
		})
	}
}

func geminiErrorStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusBadGateway:
		return "BAD_GATEWAY"
	case http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	default:
		return "INTERNAL"
	}
}
