package model

import (
	"encoding/json"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newExplicitAdapterMigrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&PlatformChannel{}, &PersonalChannel{}, &PublisherService{}, &ChannelModelEndpoint{}, &ChannelProtocolCatalog{}, &ChannelModel{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	return db
}

func TestExplicitEndpointAdapterMigrationPreservesConfiguration(t *testing.T) {
	db := newExplicitAdapterMigrationDB(t)
	customURL := "https://aggregate.example/v1beta/openai"
	channels := []PlatformChannel{
		{Id: "google-default", Name: "google-default", Protocol: "gemini-openai-compatible"},
		{Id: "google-custom", Name: "google-custom", Protocol: "51", BaseURL: &customURL, Config: `{"api_base_url":"https://api.example/google/openai","region":"east","custom_field":true}`},
		{Id: "minimax", Name: "minimax", Protocol: "minimax"},
		{Id: "azure", Name: "azure", Protocol: "azure"},
		{Id: "gemini", Name: "gemini", Protocol: "gemini"},
		{Id: "volcengine", Name: "volcengine", Protocol: "doubao"},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	rows := []ChannelModelEndpoint{
		{ChannelId: "google-default", Model: "gemini-model", Endpoint: ChannelModelEndpointChat, Enabled: true},
		{ChannelId: "google-custom", Model: "gemini-model", Endpoint: ChannelModelEndpointChat, Adapter: "legacy", BaseURL: "https://override.example/openai", Enabled: false, UpdatedAt: 123, DisabledBy: "runtime", DisabledReason: "insufficient balance", DisabledAt: 100},
		{ChannelId: "minimax", Model: "MiniMax-M4", Endpoint: ChannelModelEndpointMessages, Adapter: "legacy", HeadersJSON: `{"X-Region":"east"}`, ParametersJSON: `{"seed":9007199254740999}`, Enabled: true},
		{ChannelId: "azure", Model: "gpt-model", Endpoint: ChannelModelEndpointResponses, Enabled: true},
		{ChannelId: "gemini", Model: "gemini-model", Endpoint: ChannelModelEndpointChat, Adapter: ChannelEndpointAdapterChatCompletions, UpstreamPath: "/explicit/chat", Enabled: true},
		{ChannelId: "deleted", Model: "removed", Endpoint: ChannelModelEndpointChat},
		{ChannelId: "deleted-explicit", Model: "removed", Endpoint: ChannelModelEndpointChat, Adapter: "openai"},
		{ChannelId: "volcengine", Model: "doubao-model", Endpoint: ChannelModelEndpointChat},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ChannelModel{ChannelId: "google-default", Model: "gemini-model", Provider: "google"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ChannelProtocolCatalog{Name: "gemini-openai-compatible", ProtocolID: 51}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&PersonalChannel{Id: "personal", UserId: "u", Name: "personal", Protocol: "51", CredentialEncrypted: "unchanged"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&PublisherService{Id: "publisher", PublisherId: "owner", Name: "publisher", Protocol: "gemini-openai-compatible", BaseURL: customURL, CredentialEncrypted: "unchanged"}).Error; err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := db.Transaction(migrateExplicitEndpointAdapters); err != nil {
			t.Fatal(err)
		}
	}
	var actual []ChannelModelEndpoint
	if err := db.Order("channel_id").Find(&actual).Error; err != nil {
		t.Fatal(err)
	}
	if len(actual) != 6 {
		t.Fatalf("endpoint count = %d", len(actual))
	}
	for _, row := range actual {
		expected := map[string]string{"google-default": "openai", "google-custom": "openai", "minimax": "minimax", "azure": "azure", "volcengine": "volcengine", "gemini": ChannelEndpointAdapterChatCompletions}[row.ChannelId]
		if row.Adapter != expected {
			t.Fatalf("unexpected migrated binding: %+v", row)
		}
		if row.ChannelId == "google-custom" && (row.Enabled || row.UpdatedAt != 123 || row.DisabledAt != 100 || row.DisabledBy != "runtime" || row.DisabledReason != "insufficient balance" || row.BaseURL != rows[1].BaseURL || row.UpstreamPath != "/chat/completions") {
			t.Fatalf("disabled state changed: %+v", row)
		}
		if row.ChannelId == "minimax" && (row.HeadersJSON != rows[2].HeadersJSON || row.ParametersJSON != rows[2].ParametersJSON) {
			t.Fatalf("extension fields changed: %+v", row)
		}
		if row.ChannelId == "gemini" && row.UpstreamPath != "/explicit/chat" {
			t.Fatalf("explicit binding changed: %+v", row)
		}
	}
	var channel PlatformChannel
	if err := db.First(&channel, "id = ?", "google-custom").Error; err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(channel.Config), &cfg); err != nil {
		t.Fatal(err)
	}
	if channel.Protocol != "openai" || *channel.BaseURL != customURL || cfg["api_base_url"] != "https://api.example/google/openai" || cfg["custom_field"] != true {
		t.Fatalf("connection changed: %+v config=%v", channel, cfg)
	}
	var modelRow ChannelModel
	if err := db.First(&modelRow).Error; err != nil || modelRow.Provider != "google" {
		t.Fatalf("model provider changed: %+v %v", modelRow, err)
	}
	var personal PersonalChannel
	if err := db.First(&personal).Error; err != nil || personal.Protocol != "openai" || personal.CredentialEncrypted != "unchanged" || !strings.Contains(personal.BaseURL, "/v1beta/openai") {
		t.Fatalf("personal connection changed: %+v %v", personal, err)
	}
	var service PublisherService
	if err := db.First(&service).Error; err != nil || service.Protocol != "openai" || service.BaseURL != customURL || service.CredentialEncrypted != "unchanged" {
		t.Fatalf("publisher connection changed: %+v %v", service, err)
	}
	var count int64
	if err := db.Model(&ChannelProtocolCatalog{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("removed protocol remains: %d %v", count, err)
	}
}

func TestExplicitEndpointAdapterMigrationRollsBackUnknownProtocol(t *testing.T) {
	db := newExplicitAdapterMigrationDB(t)
	if err := db.Create(&[]PlatformChannel{
		{Id: "a", Name: "a", Protocol: "gemini-openai-compatible"},
		{Id: "b", Name: "b", Protocol: "unknown-provider"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ChannelModelEndpoint{ChannelId: "b", Model: "model", Endpoint: ChannelModelEndpointChat}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(migrateExplicitEndpointAdapters); err == nil {
		t.Fatal("unknown protocol accepted")
	}
	var protocol string
	if err := db.Model(&PlatformChannel{}).Where("id = ?", "a").Pluck("protocol", &protocol).Error; err != nil || protocol != "gemini-openai-compatible" {
		t.Fatalf("partial migration committed: %q %v", protocol, err)
	}
}
