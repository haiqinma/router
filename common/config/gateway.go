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
const DefaultGatewayUpstream = "https://api.anthropic.com"

// GatewayConfig contains only the local PC gateway's runtime settings. Its
// credentials are read from environment variables so they never enter YAML.
type GatewayConfig struct {
	ListenAddress   string
	Port            int
	UpstreamBaseURL string
	UpstreamAPIKey  string
	SharedToken     string
}

var Gateway = GatewayConfig{}

// Normalize validates the same configuration for command-line and embedded use.
func (g *GatewayConfig) Normalize() (*url.URL, error) {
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
	g.UpstreamBaseURL = strings.TrimRight(strings.TrimSpace(g.UpstreamBaseURL), "/")
	if g.UpstreamBaseURL == "" {
		g.UpstreamBaseURL = DefaultGatewayUpstream
	}
	u, err := url.Parse(g.UpstreamBaseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.User != nil || strings.ContainsAny(g.UpstreamBaseURL, "?#") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("gateway.upstream_base_url must be an HTTP(S) base URL without credentials, query, or fragment")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("gateway.upstream_base_url contains an invalid port")
		}
	}
	if u.Scheme == "http" && !strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, errors.New("gateway.upstream_base_url must use HTTPS unless it targets loopback")
	}
	g.SharedToken = strings.TrimSpace(g.SharedToken)
	g.UpstreamAPIKey = strings.TrimSpace(g.UpstreamAPIKey)
	if len(g.SharedToken) < 32 {
		return nil, errors.New("ROUTER_GATEWAY_SHARED_TOKEN must contain at least 32 bytes")
	}
	if g.UpstreamAPIKey == "" {
		return nil, errors.New("ROUTER_GATEWAY_UPSTREAM_API_KEY is required in gateway mode")
	}
	if g.SharedToken == g.UpstreamAPIKey {
		return nil, errors.New("gateway shared token must differ from the upstream API key")
	}
	return u, nil
}
