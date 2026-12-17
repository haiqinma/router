package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const DefaultGatewayPort = 18765
const (
	DefaultGatewayAnthropicUpstream = "https://api.anthropic.com"
	DefaultGatewayOpenAIUpstream    = "https://api.openai.com"
	DefaultGatewayGeminiUpstream    = "https://generativelanguage.googleapis.com"
)

// DefaultGatewayUpstream is the legacy Anthropic upstream default.
// Deprecated: use DefaultGatewayAnthropicUpstream.
const DefaultGatewayUpstream = DefaultGatewayAnthropicUpstream

type GatewayProvider string

const (
	GatewayProviderAnthropic GatewayProvider = "anthropic"
	GatewayProviderOpenAI    GatewayProvider = "openai"
	GatewayProviderGemini    GatewayProvider = "gemini"
)

// GatewayConfig contains only the local PC gateway's runtime settings. Its
// credentials are read from environment variables so they never enter YAML.
type GatewayConfig struct {
	ListenAddress string
	Port          int
	// UpstreamBaseURL and UpstreamAPIKey are the existing Anthropic settings.
	// Keep the names stable so existing PC Gateway configurations continue to work.
	UpstreamBaseURL string
	UpstreamAPIKey  string
	OpenAIBaseURL   string
	OpenAIAPIKey    string
	GeminiBaseURL   string
	GeminiAPIKey    string
	SharedToken     string
}

var Gateway = GatewayConfig{}

// Normalize preserves the original single-upstream API for callers that only
// need one target. New Gateway code should use NormalizeUpstreams.
func (g *GatewayConfig) Normalize() (*url.URL, error) {
	targets, err := g.NormalizeUpstreams()
	if err != nil {
		return nil, err
	}
	for _, provider := range []GatewayProvider{GatewayProviderAnthropic, GatewayProviderOpenAI, GatewayProviderGemini} {
		if target := targets[provider]; target != nil {
			return target, nil
		}
	}
	return nil, errors.New("no gateway upstream is configured")
}

// NormalizeUpstreams validates the Gateway configuration and returns each
// enabled provider target.
func (g *GatewayConfig) NormalizeUpstreams() (map[GatewayProvider]*url.URL, error) {
	g.ListenAddress = strings.TrimSpace(g.ListenAddress)
	if g.ListenAddress == "" || g.ListenAddress == "localhost" {
		g.ListenAddress = "127.0.0.1"
	}
	ip := net.ParseIP(g.ListenAddress)
	if ip == nil || !ip.IsLoopback() {
		return nil, errors.New("gateway.listen_address must be a loopback IP address")
	}
	g.ListenAddress = ip.String()
	if g.Port < 1 || g.Port > 65535 {
		return nil, fmt.Errorf("invalid gateway.port: %d", g.Port)
	}
	g.SharedToken = strings.TrimSpace(g.SharedToken)
	g.UpstreamAPIKey = strings.TrimSpace(g.UpstreamAPIKey)
	g.OpenAIAPIKey = strings.TrimSpace(g.OpenAIAPIKey)
	g.GeminiAPIKey = strings.TrimSpace(g.GeminiAPIKey)
	if len(g.SharedToken) < 32 {
		return nil, errors.New("ROUTER_GATEWAY_SHARED_TOKEN must contain at least 32 bytes")
	}
	if g.UpstreamAPIKey == "" && g.OpenAIAPIKey == "" && g.GeminiAPIKey == "" {
		return nil, errors.New("at least one upstream API key is required in gateway mode")
	}
	for _, key := range []string{g.UpstreamAPIKey, g.OpenAIAPIKey, g.GeminiAPIKey} {
		if key != "" && g.SharedToken == key {
			return nil, errors.New("gateway shared token must differ from every upstream API key")
		}
	}

	upstreams := []struct {
		provider   GatewayProvider
		baseURL    *string
		defaultURL string
		apiKey     string
		setting    string
	}{
		{GatewayProviderAnthropic, &g.UpstreamBaseURL, DefaultGatewayAnthropicUpstream, g.UpstreamAPIKey, "gateway.upstream_base_url"},
		{GatewayProviderOpenAI, &g.OpenAIBaseURL, DefaultGatewayOpenAIUpstream, g.OpenAIAPIKey, "gateway.openai_base_url"},
		{GatewayProviderGemini, &g.GeminiBaseURL, DefaultGatewayGeminiUpstream, g.GeminiAPIKey, "gateway.gemini_base_url"},
	}
	targets := make(map[GatewayProvider]*url.URL, len(upstreams))
	for _, upstream := range upstreams {
		baseURL := strings.TrimRight(strings.TrimSpace(*upstream.baseURL), "/")
		if baseURL == "" {
			baseURL = upstream.defaultURL
		}
		*upstream.baseURL = baseURL
		target, err := validateGatewayUpstreamURL(baseURL, upstream.setting)
		if err != nil {
			return nil, err
		}
		if upstream.apiKey == "" {
			continue
		}
		targets[upstream.provider] = target
	}
	return targets, nil
}

func validateGatewayUpstreamURL(baseURL, setting string) (*url.URL, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.User != nil || strings.ContainsAny(baseURL, "?#") || strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("%s must be an HTTP(S) base URL without credentials, query, or fragment", setting)
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%s contains an invalid port", setting)
		}
	}
	if u.Scheme == "http" && !strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, fmt.Errorf("%s must use HTTPS unless it targets loopback", setting)
	}
	return u, nil
}
