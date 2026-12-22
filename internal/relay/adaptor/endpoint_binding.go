package adaptor

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/meta"
)

func ApplyEndpointRequestURL(m *meta.Meta, original string) (string, error) {
	if m == nil || strings.TrimSpace(m.EndpointUpstreamPath) == "" {
		return original, nil
	}
	path := strings.ReplaceAll(m.EndpointUpstreamPath, "{model}", url.PathEscape(m.ActualModelName))
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return "", fmt.Errorf("endpoint upstream path must be relative to its base URL")
	}
	base := strings.TrimRight(m.BaseURL, "/")
	if base == "" {
		return "", fmt.Errorf("endpoint base URL is empty")
	}
	lowerBase := strings.ToLower(base)
	if strings.HasPrefix(path, "/v1/") && (strings.HasSuffix(lowerBase, "/v1") || strings.HasSuffix(lowerBase, "/openai")) {
		path = strings.TrimPrefix(path, "/v1")
	}
	return base + path, nil
}

// ApplyEndpointRequestHeaders runs after provider authentication. Explicit auth
// replaces the provider default while credentials remain in channel storage.
func ApplyEndpointRequestHeaders(req *http.Request, m *meta.Meta) error {
	if m == nil {
		return nil
	}
	mode := strings.ToLower(strings.TrimSpace(m.EndpointAuthMode))
	if mode != "" {
		for _, header := range []string{"Authorization", "Proxy-Authorization", "api-key", "x-api-key", "x-goog-api-key"} {
			req.Header.Del(header)
		}
		switch mode {
		case adminmodel.ChannelEndpointAuthModeBearer:
			req.Header.Set("Authorization", "Bearer "+m.APIKey)
		case adminmodel.ChannelEndpointAuthModeXAPIKey:
			req.Header.Set("x-api-key", m.APIKey)
		case adminmodel.ChannelEndpointAuthModeAPIKey:
			req.Header.Set("api-key", m.APIKey)
		case adminmodel.ChannelEndpointAuthModeGoogleKey:
			req.Header.Set("x-goog-api-key", m.APIKey)
		case adminmodel.ChannelEndpointAuthModeNone:
		default:
			return fmt.Errorf("unsupported endpoint auth mode %q", mode)
		}
	}
	headers, err := adminmodel.ParseChannelEndpointHeaders(m.EndpointHeadersJSON)
	if err != nil {
		return err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return nil
}
