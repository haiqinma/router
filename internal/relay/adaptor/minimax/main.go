package minimax

import (
	"fmt"
	"strings"

	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func GetRequestURL(meta *meta.Meta) (string, error) {
	mode := meta.Mode
	if meta.UpstreamMode != 0 {
		mode = meta.UpstreamMode
	}
	if mode == relaymode.ChatCompletions {
		baseURL := strings.TrimRight(strings.TrimSpace(meta.BaseURL), "/")
		baseURL = strings.TrimSuffix(baseURL, "/v1")
		return baseURL + "/v1/chat/completions", nil
	}
	return "", fmt.Errorf("unsupported relay mode %d for minimax", mode)
}
