package model

import (
	"testing"

	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestProviderSupportedMessagesMigrationUsesGenericAdapterAndPreservesState(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&PlatformChannel{}, &ChannelModel{}, &ChannelModelEndpoint{}, &ProviderModel{}); err != nil {
		t.Fatal(err)
	}
	channels := []PlatformChannel{
		{Id: "aggregate", Name: "aggregate", Protocol: "openai"},
		{Id: "aggregate-explicit", Name: "aggregate-explicit", Protocol: "openai"},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	modelRows := []ChannelModel{
		{ChannelId: "aggregate", Model: "MiniMax-M4", UpstreamModel: "MiniMax-M4", Provider: "minimax", Type: ProviderModelTypeText, Selected: true},
		{ChannelId: "aggregate-explicit", Model: "MiniMax-M4", UpstreamModel: "MiniMax-M4", Provider: "minimax", Type: ProviderModelTypeText, Selected: true},
		{ChannelId: "aggregate", Model: "unsupported", UpstreamModel: "unsupported", Provider: "minimax", Type: ProviderModelTypeText, Selected: true},
	}
	if err := db.Create(&modelRows).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ProviderModel{
		Provider: "minimax", Model: "MiniMax-M4", Tags: ProviderModelTypeText,
		Status: ProviderModelStatusActive, SupportedEndpoints: "/v1/chat/completions,/v1/messages",
	}).Error; err != nil {
		t.Fatal(err)
	}
	endpointRows := []ChannelModelEndpoint{
		{ChannelId: "aggregate", Model: "MiniMax-M4", Endpoint: ChannelModelEndpointMessages, Adapter: "openai", Enabled: false, UpdatedAt: 123, DisabledReason: "manual review", DisabledBy: "admin", DisabledAt: 100, BaseURL: "https://proxy.example", AuthMode: "bearer", HeadersJSON: `{"X-Region":"east"}`, ParametersJSON: `{"thinking":{"type":"enabled"}}`},
		{ChannelId: "aggregate", Model: "MiniMax-M4", Endpoint: ChannelModelEndpointChat, Adapter: "openai", Enabled: true, UpdatedAt: 234},
		{ChannelId: "aggregate", Model: "unsupported", Endpoint: ChannelModelEndpointMessages, Adapter: "openai", Enabled: false, UpdatedAt: 345},
		{ChannelId: "aggregate-explicit", Model: "MiniMax-M4", Endpoint: ChannelModelEndpointMessages, Adapter: "messages", Enabled: false, UpdatedAt: 456, DisabledBy: "runtime"},
	}
	if err := db.Create(&endpointRows).Error; err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := db.Transaction(migrateProviderSupportedMessagesAdapters); err != nil {
			t.Fatal(err)
		}
	}
	var rows []ChannelModelEndpoint
	if err := db.Order("model, endpoint, updated_at").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(endpointRows) {
		t.Fatalf("endpoint count = %d, want %d", len(rows), len(endpointRows))
	}
	for _, row := range rows {
		switch row.UpdatedAt {
		case 123:
			if row.Adapter != ChannelEndpointAdapterMessages || row.Enabled ||
				row.DisabledReason != "manual review" || row.DisabledBy != "admin" || row.DisabledAt != 100 ||
				row.BaseURL != "https://proxy.example" || row.AuthMode != "bearer" ||
				row.HeadersJSON != endpointRows[0].HeadersJSON || row.ParametersJSON != endpointRows[0].ParametersJSON {
				t.Fatalf("default Messages binding was not safely repaired: %+v", row)
			}
		case 234:
			if row.Adapter != "openai" || !row.Enabled {
				t.Fatalf("working OpenAI binding changed: %+v", row)
			}
		case 345:
			if row.Adapter != "openai" || row.Enabled {
				t.Fatalf("provider-unsupported binding changed: %+v", row)
			}
		case 456:
			if row.Adapter != ChannelEndpointAdapterMessages || row.DisabledBy != "runtime" {
				t.Fatalf("explicit Messages binding changed: %+v", row)
			}
		default:
			t.Fatalf("unexpected endpoint row: %+v", row)
		}
	}
}

func TestInitialChannelModelEndpointAdapterUsesMessagesWhenConnectionDoesNotSupportIt(t *testing.T) {
	if got := initialChannelModelEndpointAdapter(relaychannel.OpenAI, ChannelModelEndpointMessages); got != ChannelEndpointAdapterMessages {
		t.Fatalf("OpenAI connection Messages adapter = %q, want %q", got, ChannelEndpointAdapterMessages)
	}
	if got := initialChannelModelEndpointAdapter(relaychannel.OpenAI, ChannelModelEndpointChat); got != "openai" {
		t.Fatalf("OpenAI connection Chat adapter = %q, want openai", got)
	}
	if got := initialChannelModelEndpointAdapter(relaychannel.Zhipu, ChannelModelEndpointMessages); got != "zhipu" {
		t.Fatalf("Zhipu connection Messages adapter = %q, want zhipu", got)
	}
}
