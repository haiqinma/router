package channel

import "testing"

func TestResolveModelListURL(t *testing.T) {
	tests := []struct {
		name, baseURL, protocol, want string
	}{
		{"openai root", "https://api.openai.com", "openai", "https://api.openai.com/v1/models"},
		{"openai v1", "https://api.openai.com/v1", "openai", "https://api.openai.com/v1/models"},
		{"anthropic root", "https://api.anthropic.com", "anthropic", "https://api.anthropic.com/v1/models"},
		{"gemini root", "https://generativelanguage.googleapis.com", "gemini", "https://generativelanguage.googleapis.com/v1beta/models"},
		{"gemini v1beta", "https://generativelanguage.googleapis.com/v1beta", "gemini", "https://generativelanguage.googleapis.com/v1beta/models"},
		{"gemini openai compatibility", "https://generativelanguage.googleapis.com/v1beta/openai", "gemini", "https://generativelanguage.googleapis.com/v1beta/openai/models"},
		{"deepseek root", "https://api.deepseek.com", "deepseek", "https://api.deepseek.com/models"},
		{"deepseek v1", "https://api.deepseek.com/v1", "deepseek", "https://api.deepseek.com/v1/models"},
		{"zhipu root", "https://open.bigmodel.cn", "zhipu", "https://open.bigmodel.cn/api/paas/v4/models"},
		{"zhipu paas v4", "https://open.bigmodel.cn/api/paas/v4", "zhipu", "https://open.bigmodel.cn/api/paas/v4/models"},
		{"zhipu responses", "https://open.bigmodel.cn/api/v1", "zhipu", "https://open.bigmodel.cn/api/v1/models"},
		{"volcengine root", "https://ark.cn-beijing.volces.com", "volcengine", "https://ark.cn-beijing.volces.com/api/v3/models"},
		{"volcengine v3", "https://ark.cn-beijing.volces.com/api/v3", "volcengine", "https://ark.cn-beijing.volces.com/api/v3/models"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolveModelListURL(tt.baseURL, tt.protocol); got != tt.want {
				t.Fatalf("ResolveModelListURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateModelListURLOverride(t *testing.T) {
	tests := []struct {
		name, baseURL, protocol, override string
		wantErr                           bool
	}{
		{"empty uses default", "https://api.example.com/v1", "openai", "", false},
		{"same origin accepted", "https://api.example.com/v1", "openai", "https://api.example.com/catalog/models", false},
		{"same host default port accepted", "https://api.example.com/v1", "openai", "https://api.example.com:443/models", false},
		{"other host rejected", "https://api.example.com/v1", "openai", "https://catalog.example.com/models", true},
		{"other scheme rejected", "https://api.example.com/v1", "openai", "http://api.example.com/models", true},
		{"unsupported scheme rejected", "https://api.example.com/v1", "openai", "file:///tmp/models", true},
		{"relative URL rejected", "https://api.example.com/v1", "openai", "/v1/models", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateModelListURLOverride(tt.baseURL, tt.protocol, tt.override)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateModelListURLOverride() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestMiniMaxModelListURLUsesSupplierRoot(t *testing.T) {
	for _, suffix := range []string{"", "/v1", "/v1/", "/anthropic", "/anthropic/v1"} {
		base := "https://proxy.example/minimax" + suffix
		if got := ResolveModelListURL(base, "minimax"); got != "https://proxy.example/minimax/v1/models" {
			t.Errorf("models URL for %s = %s", base, got)
		}
	}
	if got := ResolveModelListURL("", "minimax"); got != "https://api.minimax.io/v1/models" {
		t.Errorf("default models URL = %s", got)
	}
}
