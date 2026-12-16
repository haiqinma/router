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
	target, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	return newHandler(cfg, target), nil
}

func newHandler(cfg config.GatewayConfig, target *url.URL) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(proxyRequest *httputil.ProxyRequest) {
			proxyRequest.SetURL(target)
			proxyRequest.Out.Host = target.Host
			proxyRequest.Out.Header.Del("Authorization")
			proxyRequest.Out.Header.Del("X-Api-Key")
			proxyRequest.Out.Header.Del("Cookie")
			proxyRequest.Out.Header.Del("Forwarded")
			proxyRequest.Out.Header.Del("X-Forwarded-For")
			proxyRequest.Out.Header.Del("X-Forwarded-Host")
			proxyRequest.Out.Header.Del("X-Forwarded-Proto")
			proxyRequest.Out.Header.Set("x-api-key", cfg.UpstreamAPIKey)
		},
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
			// Keep the same no-fixed-request-timeout behavior as Router's relay
			// client. Anthropic requests may spend several minutes before the first
			// streamed event is produced for large prompts or extended thinking.
			ResponseHeaderTimeout: 0,
			ExpectContinueTimeout: 1 * time.Second,
		},
		FlushInterval: -1,
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			response.Header.Del("Set-Cookie2")
			// Do not let the downstream Router follow an upstream redirect while
			// carrying its channel credential to a different host.
			if response.StatusCode >= 300 && response.StatusCode < 400 && response.StatusCode != http.StatusNotModified {
				return errors.New("upstream redirects are not supported")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			logger.SysWarnf("[gateway] upstream request failed method=%s path=%s", r.Method, r.URL.Path)
			writeAnthropicError(w, http.StatusBadGateway, "api_error", "upstream service is temporarily unavailable")
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", writeLiveness)
	mux.HandleFunc("GET /readyz", writeReadiness)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !allowedAnthropicRoute(r.Method, r.URL.Path) {
			writeAnthropicError(w, http.StatusNotFound, "not_found_error", "gateway route not found")
			return
		}
		if !authorized(r, cfg.SharedToken) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="router-gateway"`)
			writeAnthropicError(w, http.StatusUnauthorized, "authentication_error", "invalid gateway credentials")
			return
		}
		proxy.ServeHTTP(w, r)
	})
	return mux
}

func Run(cfg config.GatewayConfig) error {
	target, err := cfg.Normalize()
	if err != nil {
		return err
	}
	handler := newHandler(cfg, target)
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
	logger.SysLogf("starting Anthropic API gateway on %s", address)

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

func allowedAnthropicRoute(method, path string) bool {
	switch {
	case path == "/v1/messages" || path == "/v1/messages/count_tokens":
		return method == http.MethodPost
	case path == "/v1/models":
		return method == http.MethodGet
	case strings.HasPrefix(path, "/v1/models/"):
		modelID := strings.TrimPrefix(path, "/v1/models/")
		return method == http.MethodGet && modelID != "" && !strings.Contains(modelID, "/")
	default:
		return false
	}
}

func authorized(r *http.Request, expected string) bool {
	token := strings.TrimSpace(r.Header.Get("x-api-key"))
	if token == "" {
		authorization := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(authorization) >= len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
			token = strings.TrimSpace(authorization[len("Bearer "):])
		}
	}
	return token != "" && len(token) == len(expected) && subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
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

func writeAnthropicError(w http.ResponseWriter, status int, errorType, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "error",
		"error": map[string]string{
			"type":    errorType,
			"message": message,
		},
	})
}
