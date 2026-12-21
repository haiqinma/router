package minimax

import (
	"testing"

	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func TestGetRequestURL(t *testing.T) {
	for _, tt := range []struct {
		name, baseURL, want string
	}{
		{"official root", "https://api.minimax.io", "https://api.minimax.io/v1/chat/completions"},
		{"versioned base", "https://api.minimax.io/v1", "https://api.minimax.io/v1/chat/completions"},
		{"trailing slash", "https://api.minimax.io/v1/", "https://api.minimax.io/v1/chat/completions"},
		{"proxy prefix", "https://proxy.example/minimax/v1", "https://proxy.example/minimax/v1/chat/completions"},
		{"regional domain", "https://api.minimaxi.com", "https://api.minimaxi.com/v1/chat/completions"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GetRequestURL(&meta.Meta{Mode: relaymode.ChatCompletions, BaseURL: tt.baseURL})
			if err != nil || got != tt.want {
				t.Fatalf("GetRequestURL = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestGetRequestURLUsesUpstreamMode(t *testing.T) {
	got, err := GetRequestURL(&meta.Meta{
		Mode: relaymode.Responses, UpstreamMode: relaymode.ChatCompletions, BaseURL: "https://api.minimax.io/v1",
	})
	if err != nil || got != "https://api.minimax.io/v1/chat/completions" {
		t.Fatalf("GetRequestURL = %q, %v", got, err)
	}
	for _, mode := range []int{relaymode.Responses, relaymode.Messages} {
		if _, err := GetRequestURL(&meta.Meta{Mode: mode, BaseURL: "https://api.minimax.io"}); err == nil {
			t.Errorf("unsupported mode %d should return an error", mode)
		}
	}
}
