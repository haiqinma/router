package common

import (
	"strings"
	"testing"

	"github.com/yeying-community/router/common/config"
)

func TestApplyAppConfigRequiresRedisConnString(t *testing.T) {
	cfg := defaultAppConfig()
	cfg.Redis.ConnString = ""

	err := ApplyAppConfig(&cfg, false, false)
	if err == nil {
		t.Fatal("ApplyAppConfig returned nil error, want error")
	}
	if !strings.Contains(err.Error(), "redis.conn_string is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestApplyAppConfigAcceptsRedisWithoutCacheType(t *testing.T) {
	cfg := defaultAppConfig()
	cfg.Redis.ConnString = "redis://127.0.0.1:6379/0"

	if err := ApplyAppConfig(&cfg, false, false); err != nil {
		t.Fatalf("ApplyAppConfig returned error: %v", err)
	}
}

func TestApplyAppConfigModelAPILimits(t *testing.T) {
	original := []int{
		config.ModelAPIUserRPM,
		config.ModelAPIUserConcurrency,
		config.ModelAPIUserOutputTPS,
		config.ModelAPITokenRPM,
		config.ModelAPITokenConcurrency,
		config.ModelAPITokenOutputTPS,
		config.ModelAPIConcurrencyLeaseSeconds,
	}
	t.Cleanup(func() {
		config.ModelAPIUserRPM = original[0]
		config.ModelAPIUserConcurrency = original[1]
		config.ModelAPIUserOutputTPS = original[2]
		config.ModelAPITokenRPM = original[3]
		config.ModelAPITokenConcurrency = original[4]
		config.ModelAPITokenOutputTPS = original[5]
		config.ModelAPIConcurrencyLeaseSeconds = original[6]
	})

	cfg := defaultAppConfig()
	cfg.Redis.ConnString = "redis://127.0.0.1:6379/0"
	cfg.RateLimit.ModelAPIUserRPM = 30
	cfg.RateLimit.ModelAPIUserConcurrency = 8
	cfg.RateLimit.ModelAPIUserOutputTPS = 120
	cfg.RateLimit.ModelAPITokenRPM = 12
	cfg.RateLimit.ModelAPITokenConcurrency = 3
	cfg.RateLimit.ModelAPITokenOutputTPS = 60
	cfg.RateLimit.ModelAPIConcurrencyLeaseSeconds = 45
	if err := ApplyAppConfig(&cfg, false, false); err != nil {
		t.Fatalf("ApplyAppConfig returned error: %v", err)
	}
	if config.ModelAPIUserRPM != 30 || config.ModelAPIUserConcurrency != 8 ||
		config.ModelAPIUserOutputTPS != 120 ||
		config.ModelAPITokenRPM != 12 || config.ModelAPITokenConcurrency != 3 ||
		config.ModelAPITokenOutputTPS != 60 ||
		config.ModelAPIConcurrencyLeaseSeconds != 45 {
		t.Fatalf("model API limits were not applied: user=%d/%d/%d token=%d/%d/%d lease=%d",
			config.ModelAPIUserRPM, config.ModelAPIUserConcurrency, config.ModelAPIUserOutputTPS,
			config.ModelAPITokenRPM, config.ModelAPITokenConcurrency, config.ModelAPITokenOutputTPS,
			config.ModelAPIConcurrencyLeaseSeconds)
	}

	invalidConfigs := []struct {
		name string
		edit func(*AppConfig)
	}{
		{"negative user RPM", func(cfg *AppConfig) { cfg.RateLimit.ModelAPIUserRPM = -1 }},
		{"negative user output TPS", func(cfg *AppConfig) { cfg.RateLimit.ModelAPIUserOutputTPS = -1 }},
		{"negative token concurrency", func(cfg *AppConfig) { cfg.RateLimit.ModelAPITokenConcurrency = -1 }},
		{"negative token output TPS", func(cfg *AppConfig) { cfg.RateLimit.ModelAPITokenOutputTPS = -1 }},
		{"short lease", func(cfg *AppConfig) { cfg.RateLimit.ModelAPIConcurrencyLeaseSeconds = 4 }},
		{"long lease", func(cfg *AppConfig) { cfg.RateLimit.ModelAPIConcurrencyLeaseSeconds = 3601 }},
	}
	for _, testCase := range invalidConfigs {
		t.Run(testCase.name, func(t *testing.T) {
			invalid := defaultAppConfig()
			invalid.Redis.ConnString = "redis://127.0.0.1:6379/0"
			testCase.edit(&invalid)
			if err := ApplyAppConfig(&invalid, false, false); err == nil {
				t.Fatal("ApplyAppConfig returned nil error for an invalid model API limit")
			}
		})
	}
}

func TestApplyAppConfigForModeRequiresRedisExceptMigration(t *testing.T) {
	for _, mode := range []config.RuntimeMode{config.RuntimeModeCluster, config.RuntimeModeAPI, config.RuntimeModeWorker} {
		t.Run(string(mode), func(t *testing.T) {
			cfg := defaultAppConfig()
			cfg.Redis.ConnString = ""
			if err := ApplyAppConfigForMode(&cfg, false, false, mode); err == nil || !strings.Contains(err.Error(), "redis.conn_string is required") {
				t.Fatalf("ApplyAppConfigForMode(%s) error = %v, want Redis requirement", mode, err)
			}
		})
	}

	cfg := defaultAppConfig()
	cfg.Redis.ConnString = ""
	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeMigrate); err != nil {
		t.Fatalf("migration mode rejected an empty Redis configuration: %v", err)
	}
}

func TestMigrationModeDoesNotRequireAPIListenPort(t *testing.T) {
	cfg := defaultAppConfig()
	cfg.Server.Port = 0
	cfg.Database.SQLDSN = "postgres://router:test@127.0.0.1/router?sslmode=disable"
	cfg.Redis.ConnString = ""

	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeMigrate); err != nil {
		t.Fatalf("ApplyAppConfigForMode(migrate) error = %v, want success without Redis or an API port", err)
	}
}

func TestApplyAppConfigRuntimeResponsibilities(t *testing.T) {
	originalMode := config.Mode
	t.Cleanup(func() { config.Mode = originalMode })
	for _, mode := range []config.RuntimeMode{config.RuntimeModeCluster, config.RuntimeModeAPI, config.RuntimeModeWorker, config.RuntimeModeMigrate} {
		t.Run(string(mode), func(t *testing.T) {
			cfg := defaultAppConfig()
			cfg.Redis.ConnString = "redis://127.0.0.1:6379/0"
			if err := ApplyAppConfigForMode(&cfg, false, false, mode); err != nil {
				t.Fatal(err)
			}
			wantWorkers := mode == config.RuntimeModeCluster || mode == config.RuntimeModeWorker
			if config.Mode != mode || config.RunsBackgroundWorkers() != wantWorkers {
				t.Fatalf("mode=%q workers=%v, want mode=%q workers=%v", config.Mode, config.RunsBackgroundWorkers(), mode, wantWorkers)
			}
		})
	}
	cfg := defaultAppConfig()
	cfg.Redis.ConnString = "redis://127.0.0.1:6379/0"
	if err := ApplyAppConfig(&cfg, false, false); err != nil {
		t.Fatal(err)
	}
	if !config.IsClusterMode() || !config.RunsBackgroundWorkers() {
		t.Fatal("default mode must run a complete cluster instance")
	}
}

func TestParseRuntimeMode(t *testing.T) {
	for _, value := range []string{"cluster", "migrate", "api", "worker", "gateway"} {
		mode, err := parseRuntimeMode(value)
		if err != nil || string(mode) != value {
			t.Fatalf("parseRuntimeMode(%q) = %q, %v", value, mode, err)
		}
	}
	for _, value := range []string{"legacy", "master", "slave", "unknown"} {
		if _, err := parseRuntimeMode(value); err == nil {
			t.Fatalf("parseRuntimeMode(%q) must reject removed or invalid mode", value)
		}
	}
}

func TestGatewayModeRequiresNoDatabaseOrRedis(t *testing.T) {
	originalMode := config.Mode
	originalGateway := config.Gateway
	originalPort := *Port
	originalLogDir := *LogDir
	t.Cleanup(func() {
		config.Mode = originalMode
		config.Gateway = originalGateway
		*Port = originalPort
		*LogDir = originalLogDir
	})
	t.Setenv("ROUTER_GATEWAY_SHARED_TOKEN", "gateway-shared-token-0123456789abcdef")
	t.Setenv("ROUTER_GATEWAY_UPSTREAM_API_KEY", "anthropic-console-key")
	t.Setenv("ROUTER_GATEWAY_OPENAI_API_KEY", "openai-api-key")
	t.Setenv("ROUTER_GATEWAY_GEMINI_API_KEY", "gemini-api-key")

	cfg := defaultAppConfig()
	cfg.Server.Port = 0
	cfg.Database.SQLDSN = ""
	cfg.Redis.ConnString = ""
	cfg.Gateway = GatewayConfig{
		ListenAddress:   "127.0.0.1",
		Port:            18765,
		UpstreamBaseURL: "https://api.anthropic.com",
	}
	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeGateway); err != nil {
		t.Fatalf("gateway config rejected empty database/redis values: %v", err)
	}
	if !config.IsGatewayMode() || config.RunsBackgroundWorkers() {
		t.Fatalf("gateway mode=%q background workers=%v", config.Mode, config.RunsBackgroundWorkers())
	}
	if config.Gateway.ListenAddress != "127.0.0.1" || config.Gateway.Port != 18765 || config.Gateway.UpstreamBaseURL != "https://api.anthropic.com" {
		t.Fatal("unexpected Gateway listener or upstream URL")
	}
	if config.Gateway.OpenAIBaseURL != "https://api.openai.com" || config.Gateway.GeminiBaseURL != "https://generativelanguage.googleapis.com" {
		t.Fatal("unexpected OpenAI or Gemini upstream URL")
	}
	if config.Gateway.SharedToken != "gateway-shared-token-0123456789abcdef" || config.Gateway.UpstreamAPIKey != "anthropic-console-key" {
		t.Fatal("gateway credentials were not loaded from the process environment")
	}
	if config.Gateway.OpenAIAPIKey != "openai-api-key" || config.Gateway.GeminiAPIKey != "gemini-api-key" {
		t.Fatal("OpenAI or Gemini credentials were not loaded from the process environment")
	}
	cfg.Gateway.Port = 19333
	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeGateway); err != nil || *Port != 19333 || config.Gateway.Port != 19333 {
		t.Fatalf("YAML gateway.port was not applied: %v", err)
	}
	*Port = 19555
	if err := ApplyAppConfigForMode(&cfg, true, false, config.RuntimeModeGateway); err != nil || config.Gateway.Port != 19555 {
		t.Fatalf("--port did not override gateway.port: %v", err)
	}
	if _, err := loadAppConfig(t.TempDir()+"/missing.yaml", config.RuntimeModeGateway); err == nil || !strings.Contains(err.Error(), "config.gateway.yaml.template") {
		t.Fatalf("expected missing Gateway config to name its template, got %v", err)
	}
}

func TestGatewayModeRejectsMissingOrUnsafeCredentialsAndAddress(t *testing.T) {
	originalMode := config.Mode
	originalGateway := config.Gateway
	originalPort := *Port
	originalLogDir := *LogDir
	t.Cleanup(func() {
		config.Mode = originalMode
		config.Gateway = originalGateway
		*Port = originalPort
		*LogDir = originalLogDir
	})
	t.Setenv("ROUTER_GATEWAY_SHARED_TOKEN", "gateway-shared-token-0123456789abcdef")
	t.Setenv("ROUTER_GATEWAY_UPSTREAM_API_KEY", "anthropic-console-key")
	t.Setenv("ROUTER_GATEWAY_OPENAI_API_KEY", "")
	t.Setenv("ROUTER_GATEWAY_GEMINI_API_KEY", "")

	base := defaultAppConfig()
	base.Gateway = GatewayConfig{ListenAddress: "127.0.0.1", Port: 18765, UpstreamBaseURL: "https://api.anthropic.com"}
	cases := []struct {
		name string
		edit func(*AppConfig)
	}{
		{name: "public listener", edit: func(cfg *AppConfig) { cfg.Gateway.ListenAddress = "0.0.0.0" }},
		{name: "remote plaintext upstream", edit: func(cfg *AppConfig) { cfg.Gateway.UpstreamBaseURL = "http://api.anthropic.com" }},
		{name: "invalid port", edit: func(cfg *AppConfig) { cfg.Gateway.Port = 65536 }},
		{name: "empty host", edit: func(cfg *AppConfig) { cfg.Gateway.UpstreamBaseURL = "https://:443" }},
		{name: "invalid upstream port", edit: func(cfg *AppConfig) { cfg.Gateway.UpstreamBaseURL = "https://example.com:70000" }},
		{name: "upstream query", edit: func(cfg *AppConfig) { cfg.Gateway.UpstreamBaseURL = "https://example.com?beta=1" }},
		{name: "OpenAI upstream credentials", edit: func(cfg *AppConfig) { cfg.Gateway.OpenAIBaseURL = "https://user:pass@example.com" }},
		{name: "Gemini remote plaintext", edit: func(cfg *AppConfig) { cfg.Gateway.GeminiBaseURL = "http://generativelanguage.googleapis.com" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.edit(&cfg)
			if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeGateway); err == nil {
				t.Fatal("gateway configuration unexpectedly succeeded")
			}
		})
	}
	t.Setenv("ROUTER_GATEWAY_UPSTREAM_API_KEY", "")
	if err := ApplyAppConfigForMode(&base, false, false, config.RuntimeModeGateway); err == nil || !strings.Contains(err.Error(), "at least one upstream API key") {
		t.Fatalf("missing upstream key error=%v", err)
	}
	t.Setenv("ROUTER_GATEWAY_SHARED_TOKEN", "short")
	t.Setenv("ROUTER_GATEWAY_UPSTREAM_API_KEY", "anthropic-console-key")
	if err := ApplyAppConfigForMode(&base, false, false, config.RuntimeModeGateway); err == nil || !strings.Contains(err.Error(), "at least 32 bytes") {
		t.Fatalf("weak shared token error=%v", err)
	}
}

func TestNormalizeTrustedIssuerDIDsRequiresDidKey(t *testing.T) {
	const validIssuer = "did:key:z6MknfU5M7AQe5P27LTneQDa8WuTQKsMADeFBrn8RKG4DqGu"

	got, err := normalizeTrustedIssuerDIDs([]string{"", " " + validIssuer + " ", validIssuer})
	if err != nil {
		t.Fatalf("normalizeTrustedIssuerDIDs returned error: %v", err)
	}
	if len(got) != 1 || got[0] != validIssuer {
		t.Fatalf("normalizeTrustedIssuerDIDs = %#v, want single valid issuer", got)
	}

	_, err = normalizeTrustedIssuerDIDs([]string{"did:web:127.0.0.1:8100"})
	if err == nil {
		t.Fatal("normalizeTrustedIssuerDIDs returned nil error, want invalid did:key error")
	}
	if !strings.Contains(err.Error(), "ucan.trusted_issuer_dids contains invalid issuer DID") {
		t.Fatalf("unexpected error: %v", err)
	}
}
