package model

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yeying-community/router/common/config"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestPersonalProviderCredentialEncryptionRoundTrip(t *testing.T) {
	previousSecret := config.JWTSecret
	previousFallbacks := config.JWTFallbackSecrets
	config.JWTSecret = "current-test-secret"
	config.JWTFallbackSecrets = nil
	t.Cleanup(func() {
		config.JWTSecret = previousSecret
		config.JWTFallbackSecrets = previousFallbacks
	})

	encrypted, err := encryptPersonalProviderCredential(" sk-personal-secret ")
	if err != nil {
		t.Fatalf("encryptPersonalProviderCredential() error = %v", err)
	}
	if encrypted == "sk-personal-secret" {
		t.Fatal("credential was stored as plaintext")
	}
	decrypted, err := decryptPersonalProviderCredential(encrypted)
	if err != nil {
		t.Fatalf("decryptPersonalProviderCredential() error = %v", err)
	}
	if decrypted != "sk-personal-secret" {
		t.Fatalf("decrypted credential = %q, want %q", decrypted, "sk-personal-secret")
	}
}

func TestPersonalChannelModelListURLOverridePersistsAndCanBeCleared(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannel{}); err != nil {
		t.Fatalf("migrate personal channels: %v", err)
	}
	previousDB := DB
	previousSecret := config.JWTSecret
	previousFallbacks := config.JWTFallbackSecrets
	DB = db
	config.JWTSecret = "personal-model-list-test-secret"
	config.JWTFallbackSecrets = nil
	t.Cleanup(func() {
		DB = previousDB
		config.JWTSecret = previousSecret
		config.JWTFallbackSecrets = previousFallbacks
	})

	connection := &PersonalChannel{
		UserId: "user-a", Name: "OpenAI", Protocol: "openai",
		BaseURL:              "https://1.1.1.1/v1",
		ModelListURLOverride: "https://1.1.1.1/catalog/models",
		Models:               []string{"gpt-test"}, Status: PersonalChannelStatusEnabled,
	}
	if err := CreatePersonalChannel(connection, "test-key"); err != nil {
		t.Fatalf("create personal channel: %v", err)
	}
	loaded, err := GetPersonalChannel("user-a", connection.Id)
	if err != nil {
		t.Fatalf("get personal channel: %v", err)
	}
	if loaded.ModelListURL != "https://1.1.1.1/catalog/models" {
		t.Fatalf("effective model list URL = %q", loaded.ModelListURL)
	}

	loaded.ModelListURLOverride = ""
	if err := UpdatePersonalChannel(loaded, nil); err != nil {
		t.Fatalf("clear model list override: %v", err)
	}
	loaded, err = GetPersonalChannel("user-a", connection.Id)
	if err != nil {
		t.Fatalf("reload personal channel: %v", err)
	}
	if loaded.ModelListURLOverride != "" || loaded.ModelListURL != "https://1.1.1.1/v1/models" {
		t.Fatalf("cleared override was not restored to default: override=%q effective=%q", loaded.ModelListURLOverride, loaded.ModelListURL)
	}
}

func TestListPersonalChannelModelsOnlyReturnsEnabledConnectionModels(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannel{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	rows := []PersonalChannel{
		{Id: "p1", UserId: "u1", Name: "enabled", Status: PersonalChannelStatusEnabled, ModelsJSON: `["gpt-5.1","gpt-5.1"]`},
		{Id: "p2", UserId: "u1", Name: "disabled", Status: PersonalChannelStatusDisabled, ModelsJSON: `["claude-opus"]`},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed connections: %v", err)
	}
	if err := migratePersonalDefaultGroups(db); err != nil {
		t.Fatal(err)
	}
	models, err := ListPersonalChannelModels("u1")
	if err != nil {
		t.Fatalf("ListPersonalChannelModels() error = %v", err)
	}
	if len(models) != 1 || models[0] != "gpt-5.1" {
		t.Fatalf("models = %#v, want [gpt-5.1]", models)
	}
}

func TestPersonalChannelRuntimeCandidatesArePublished(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannel{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := DB
	previousSecret := config.JWTSecret
	previousFallbacks := config.JWTFallbackSecrets
	DB = db
	config.JWTSecret = "personal-channel-test-secret"
	config.JWTFallbackSecrets = nil
	t.Cleanup(func() {
		DB = previousDB
		config.JWTSecret = previousSecret
		config.JWTFallbackSecrets = previousFallbacks
	})

	credential, err := encryptPersonalProviderCredential("test-key")
	if err != nil {
		t.Fatalf("encrypt credential: %v", err)
	}
	connection := PersonalChannel{
		Id: "personal-test-id", UserId: "user-1", Name: "OpenAI",
		Protocol: "openai", BaseURL: "https://api.openai.com/v1",
		CredentialEncrypted: credential, ModelsJSON: `["gpt-5.6-sol"]`,
		Status: PersonalChannelStatusEnabled,
	}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatalf("seed personal channel: %v", err)
	}

	if err := migratePersonalDefaultGroups(db); err != nil {
		t.Fatal(err)
	}
	channels, err := ListPersonalChannelCandidatesForModel("user-1", "gpt-5.6-sol")
	if err != nil {
		t.Fatalf("ListPersonalChannelCandidatesForModel() error = %v", err)
	}
	if len(channels) != 1 || len(channels[0].ChannelModels) != 1 {
		t.Fatalf("personal runtime candidates = %#v, want one channel with one model", channels)
	}
	row := channels[0].ChannelModels[0]
	if !IsChannelModelPublished(row) {
		t.Fatalf("personal runtime model is not published: %#v", row)
	}
	if len(row.Endpoints) != 1 || row.Endpoints[0] != ChannelModelEndpointResponses {
		t.Fatalf("personal OpenAI model endpoints = %#v, want [%s]", row.Endpoints, ChannelModelEndpointResponses)
	}
}

func TestMergePersonalChannelModelsIntoEntitlementsKeepsPrivateSourceSeparate(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannel{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	if err := db.Create(&PersonalChannel{
		Id: "p1", UserId: "u1", Name: "My OpenAI", Status: PersonalChannelStatusEnabled,
		ModelsJSON: `["gpt-5.1","private-model"]`,
	}).Error; err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	payload := UserEntitlementModelsPayload{
		Models: []string{"gpt-5.1"},
		Items: []UserAvailableModel{{
			Model: "gpt-5.1", Provider: "openai", ProviderLabel: "OpenAI",
			Sources: []UserEntitlementModelSource{{SourceType: UserEntitlementSourcePackage, SourceID: "pkg", GroupID: "group"}},
		}},
	}
	if err := migratePersonalDefaultGroups(db); err != nil {
		t.Fatal(err)
	}
	merged, err := MergePersonalChannelModelsIntoEntitlements("u1", payload)
	if err != nil {
		t.Fatalf("MergePersonalChannelModelsIntoEntitlements() error = %v", err)
	}
	if len(merged.Models) != 2 || merged.Models[0] != "gpt-5.1" || merged.Models[1] != "private-model" {
		t.Fatalf("models = %#v, want [gpt-5.1 private-model]", merged.Models)
	}
	var privateItem *UserAvailableModel
	for index := range merged.Items {
		if merged.Items[index].Model == "private-model" {
			privateItem = &merged.Items[index]
		}
	}
	if privateItem == nil || privateItem.Provider != PersonalChannelSourceType || len(privateItem.Sources) != 1 {
		t.Fatalf("private model item = %#v", privateItem)
	}
	if privateItem.Sources[0].GroupID != "" || privateItem.Sources[0].SourceID != "p1" {
		t.Fatalf("private source = %#v, must not carry a community group", privateItem.Sources[0])
	}
}

func TestPersonalProviderCredentialUsesFallbackSecret(t *testing.T) {
	previousSecret := config.JWTSecret
	previousFallbacks := config.JWTFallbackSecrets
	config.JWTSecret = "old-secret"
	config.JWTFallbackSecrets = nil
	encrypted, err := encryptPersonalProviderCredential("sk-rotated")
	if err != nil {
		t.Fatalf("encryptPersonalProviderCredential() error = %v", err)
	}
	config.JWTSecret = "new-secret"
	config.JWTFallbackSecrets = []string{"old-secret"}
	t.Cleanup(func() {
		config.JWTSecret = previousSecret
		config.JWTFallbackSecrets = previousFallbacks
	})
	decrypted, err := decryptPersonalProviderCredential(encrypted)
	if err != nil || decrypted != "sk-rotated" {
		t.Fatalf("fallback decrypt = %q, %v", decrypted, err)
	}
}

func TestNormalizePersonalRoutePolicy(t *testing.T) {
	tests := map[string]string{
		"":                   PersonalRoutePolicyPersonalFirst,
		"community_fallback": PersonalRoutePolicyPersonalFirst,
		"personal_only":      PersonalRoutePolicyPersonalOnly,
		"community_only":     PersonalRoutePolicyCommunityOnly,
		"community_first":    PersonalRoutePolicyCommunityFirst,
	}
	for input, want := range tests {
		if got := NormalizePersonalRoutePolicy(input); got != want {
			t.Errorf("NormalizePersonalRoutePolicy(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPersonalProviderProtocolAndRoutePolicyValidation(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic", "gemini", "ali", "deepseek", "minimax"} {
		if !IsPersonalProviderProtocol(protocol) {
			t.Fatalf("protocol %q should be supported", protocol)
		}
	}
	if IsPersonalProviderProtocol("unknown-provider") {
		t.Fatal("unknown provider protocol must not be supported")
	}
	if !IsPersonalRoutePolicy(PersonalRoutePolicyPersonalFirst) {
		t.Fatal("personal_first should be a valid route policy")
	}
	if IsPersonalRoutePolicy("unexpected") {
		t.Fatal("unexpected route policy must not be valid")
	}
}

func TestDeletePersonalChannelModelRouteRequiresOwnership(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannelModelRoute{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	if err := db.Create(&PersonalChannelModelRoute{UserId: "owner", Model: "gpt-5.1", RoutePolicy: PersonalRoutePolicyPersonalOnly}).Error; err != nil {
		t.Fatalf("seed route: %v", err)
	}
	if err := DeletePersonalChannelModelRoute("other-user", "gpt-5.1"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("cross-user delete error = %v, want record not found", err)
	}
	var count int64
	if err := db.Model(&PersonalChannelModelRoute{}).Where("user_id = ? AND model = ?", "owner", "gpt-5.1").Count(&count).Error; err != nil {
		t.Fatalf("count route: %v", err)
	}
	if count != 1 {
		t.Fatalf("cross-user delete removed route, count = %d", count)
	}
}

func TestResolvePersonalRoutePolicyDoesNotRelaxTokenSourceBoundary(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannelModelRoute{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	if err := db.Create(&PersonalChannelModelRoute{UserId: "user-a", Model: "model-a", RoutePolicy: PersonalRoutePolicyCommunityFirst}).Error; err != nil {
		t.Fatalf("seed model route: %v", err)
	}
	if got := ResolvePersonalRoutePolicy("user-a", &Token{RoutePolicy: PersonalRoutePolicyPersonalOnly}, "model-a"); got != PersonalRoutePolicyPersonalOnly {
		t.Fatalf("personal_only token was relaxed to %q", got)
	}
	if got := ResolvePersonalRoutePolicy("user-a", &Token{RoutePolicy: PersonalRoutePolicyCommunityOnly}, "model-a"); got != PersonalRoutePolicyCommunityOnly {
		t.Fatalf("community_only token was relaxed to %q", got)
	}
	if got := ResolvePersonalRoutePolicy("user-a", &Token{RoutePolicy: PersonalRoutePolicyPersonalFirst}, "model-a"); got != PersonalRoutePolicyCommunityFirst {
		t.Fatalf("flexible token policy = %q, want community_first", got)
	}
}

func TestVerifyPersonalChannelPersistsSafeHealthStatus(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannel{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := DB
	previousSecret := config.JWTSecret
	previousRequest := doPersonalProviderVerificationRequest
	DB = db
	config.JWTSecret = "personal-provider-verification-test-secret"
	doPersonalProviderVerificationRequest = func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.openai.com/v1/models" {
			t.Fatalf("verification URL = %q", req.URL.String())
		}
		if req.Header.Get("Authorization") != "Bearer sk-test" {
			t.Fatalf("Authorization = %q", req.Header.Get("Authorization"))
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[]}`))}, nil
	}
	t.Cleanup(func() {
		DB = previousDB
		config.JWTSecret = previousSecret
		doPersonalProviderVerificationRequest = previousRequest
	})
	connection := &PersonalChannel{UserId: "user-a", Name: "OpenAI", Protocol: "openai", Models: []string{"gpt-5.1"}, Status: PersonalChannelStatusEnabled}
	if err := CreatePersonalChannel(connection, "sk-test"); err != nil {
		t.Fatalf("create connection: %v", err)
	}
	verified, err := VerifyPersonalChannel("user-a", connection.Id)
	if err != nil {
		t.Fatalf("VerifyPersonalChannel: %v", err)
	}
	if !verified.LastCheckOK || verified.LastCheckedAt == 0 || verified.LastCheckError != "" {
		t.Fatalf("verification result = %+v", verified)
	}
	var stored PersonalChannel
	if err := db.First(&stored, "id = ?", connection.Id).Error; err != nil {
		t.Fatalf("load stored connection: %v", err)
	}
	if !stored.LastCheckOK || stored.LastCheckedAt == 0 || stored.LastCheckError != "" {
		t.Fatalf("stored verification result = %+v", stored)
	}
}

func TestPersonalProviderVerificationEndpointUsesProtocolHeaders(t *testing.T) {
	for _, baseURL := range []string{"", "https://api.deepseek.com/", "https://gateway.example/deepseek"} {
		endpoint, err := personalProviderVerificationEndpoint(&PersonalChannel{Protocol: "deepseek", BaseURL: baseURL})
		want := strings.TrimRight(baseURL, "/") + "/models"
		if baseURL == "" {
			want = "https://api.deepseek.com/models"
		}
		if err != nil || endpoint != want {
			t.Fatalf("deepseek endpoint for %q = %q, %v, want %q", baseURL, endpoint, err, want)
		}
	}
	endpoint, err := personalProviderVerificationEndpoint(&PersonalChannel{Protocol: "gemini"})
	if err != nil || endpoint != "https://generativelanguage.googleapis.com/v1beta/models" {
		t.Fatalf("gemini endpoint = %q, %v", endpoint, err)
	}
	endpoint, err = personalProviderVerificationEndpoint(&PersonalChannel{Protocol: "ali"})
	if err != nil || endpoint != "https://dashscope.aliyuncs.com/compatible-mode/v1/models" {
		t.Fatalf("ali endpoint = %q, %v", endpoint, err)
	}
	endpoint, err = personalProviderVerificationEndpoint(&PersonalChannel{
		Protocol: "anthropic",
		BaseURL:  "https://api.deepseek.com/anthropic",
	})
	if err != nil || endpoint != "https://api.deepseek.com/models" {
		t.Fatalf("DeepSeek Anthropic verification endpoint = %q, %v", endpoint, err)
	}
	if _, err := personalProviderVerificationEndpoint(&PersonalChannel{
		Protocol: "anthropic",
		BaseURL:  "https://api.deepseek.com",
	}); err == nil {
		t.Fatal("DeepSeek Anthropic protocol without the /anthropic base path should be rejected")
	}
}

func TestVerifyDeepSeekAnthropicUsesAnthropicKeyHeader(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&PersonalChannel{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := DB
	previousSecret := config.JWTSecret
	previousRequest := doPersonalProviderVerificationRequest
	DB = db
	config.JWTSecret = "deepseek-anthropic-verification-test-secret"
	doPersonalProviderVerificationRequest = func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.deepseek.com/models" {
			t.Fatalf("verification URL = %q", req.URL.String())
		}
		if req.Header.Get("x-api-key") != "sk-deepseek-test" {
			t.Fatalf("x-api-key = %q", req.Header.Get("x-api-key"))
		}
		if req.Header.Get("anthropic-version") == "" {
			t.Fatal("anthropic-version header is missing")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[]}`))}, nil
	}
	t.Cleanup(func() {
		DB = previousDB
		config.JWTSecret = previousSecret
		doPersonalProviderVerificationRequest = previousRequest
	})
	connection := &PersonalChannel{
		UserId: "user-a", Name: "DeepSeek", Protocol: "anthropic",
		BaseURL: "https://api.deepseek.com/anthropic", Models: []string{"deepseek-v4-pro"},
		Status: PersonalChannelStatusEnabled,
	}
	if err := CreatePersonalChannel(connection, "sk-deepseek-test"); err != nil {
		t.Fatalf("create connection: %v", err)
	}
	verified, err := VerifyPersonalChannel("user-a", connection.Id)
	if err != nil {
		t.Fatalf("verify connection: %v", err)
	}
	if !verified.LastCheckOK || verified.LastCheckError != "" {
		t.Fatalf("verification result = %+v", verified)
	}
}

func TestPersonalDefaultGroupMigrationAndProbeEligibility(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&PersonalChannel{}); err != nil {
		t.Fatal(err)
	}
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
	channels := []PersonalChannel{
		{Id: "active", UserId: "using", Status: PersonalChannelStatusEnabled},
		{Id: "paused", UserId: "using", Status: PersonalChannelStatusDisabled},
		{Id: "inactive", UserId: "idle", Status: PersonalChannelStatusDisabled},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	migrations := []versionedMigration{{Version: "personal_group", Up: migratePersonalDefaultGroups}}
	if err := runVersionedMigrations(db, "main", migrations); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]bool{"using": true, "idle": false, "new": false} {
		if got, err := PersonalDefaultGroupEnabled(user); err != nil || got != want {
			t.Fatalf("enabled(%s)=%t, err=%v", user, got, err)
		}
	}
	probes, err := ListPersonalChannelsForProbes()
	if err != nil || len(probes) != 1 || probes[0].Id != "active" {
		t.Fatalf("probe selection %v %v", probes, err)
	}
	if err := SetPersonalDefaultGroupEnabled("using", false); err != nil {
		t.Fatal(err)
	}
	if err := runVersionedMigrations(db, "main", migrations); err != nil {
		t.Fatal(err)
	}
	probes, err = ListPersonalChannelsForProbes()
	if err != nil || len(probes) != 0 {
		t.Fatalf("disabled owner still probed: %v %v", probes, err)
	}
}

func TestMiniMaxPersonalChannelVerification(t *testing.T) {
	previousRequest := doPersonalProviderVerificationRequest
	t.Cleanup(func() { doPersonalProviderVerificationRequest = previousRequest })
	doPersonalProviderVerificationRequest = func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.minimax.io/v1/models" || req.Header.Get("Authorization") != "Bearer minimax-test-key" {
			t.Fatalf("verification request = %s headers=%v", req.URL, req.Header)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"MiniMax-M4"}]}`))}, nil
	}
	if err := verifyPersonalProviderCredential(&PersonalChannel{Protocol: "minimax"}, "minimax-test-key"); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{"https://api.minimax.io", "https://api.minimax.io/v1", "https://api.minimax.io/anthropic/v1"} {
		got, err := publisherServiceVerificationEndpoint(&PublisherService{Protocol: "minimax", BaseURL: base})
		if err != nil || got != "https://api.minimax.io/v1/models" {
			t.Fatalf("publisher verification URL=%s err=%v", got, err)
		}
	}
}
