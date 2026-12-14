package model

import (
	"slices"
	"testing"
)

func TestProviderCatalogRefresh20261203OfficialGeminiModels(t *testing.T) {
	details := providerMigrationDetailsByProvider(t)["google"]
	tests := []struct {
		name          string
		input, output float64
		endpoint      string
	}{
		{"gemini-4-carbon", 0.004, 0.02, ChannelModelEndpointChat},
		{"gemini-4-neon", 0.003, 0.015, ChannelModelEndpointChat},
		{"gemini-4-hydrogen", 0.0015, 0.0075, ChannelModelEndpointChat},
		{"gemini-4-argon", 0.004, 0.02, ChannelModelEndpointChat},
		{"gemini-3.8-flash", 0.00075, 0.00375, ChannelModelEndpointChat},
		{"gemini-3.6-flash", 0.00075, 0.00375, ChannelModelEndpointChat},
		{"gemini-3.5-flash-lite", 0.0003, 0.0025, ChannelModelEndpointChat},
		{"gemini-3.1-flash-lite", 0.00025, 0.0015, ChannelModelEndpointChat},
		{"gemini-3-flash-preview", 0.0005, 0.003, ChannelModelEndpointChat},
		{"gemini-3.1-pro-preview", 0.002, 0.012, ChannelModelEndpointChat},
		{"gemini-3.1-pro-preview-customtools", 0.002, 0.012, ChannelModelEndpointChat},
		{"gemini-4-live", 0.003, 0.012, ""},
		{"gemini-4-live-translate", 0.0035, 0.021, ""},
		{"gemini-3.8-live", 0.003, 0.012, ""},
		{"gemini-3.8-live-extended-thinking", 0.003, 0.012, ""},
		{"gemini-3.1-flash-live-preview", 0.003, 0.012, ""},
		{"gemini-3.5-live-translate-preview", 0.0035, 0.021, ""},
		{"gemini-2.5-flash-native-audio-preview-12-2025", 0.003, 0.012, ""},
		{"gemini-3.8-flash-tts", 0.0005, 0.009, ""},
		{"gemini-3.8-flash-lite-tts", 0.0005, 0.006, ""},
		{"gemini-3.1-flash-tts-preview", 0.001, 0.02, ""},
		{"gemini-2.5-flash-preview-tts", 0.0005, 0.01, ""},
		{"gemini-2.5-pro-preview-tts", 0.001, 0.02, ""},
		{"gemini-3.5-transcribe", 0.002, 0.012, ""},
		{"gemini-3.5-transcribe-live", 0.0035, 0.021, ""},
		{"gemini-nano-banana-2.1", 0.0015, 0.03, ""},
		{"gemini-3.1-flash-image", 0.0005, 0.06, ""},
		{"gemini-3.1-flash-lite-image", 0.00025, 0.03, ""},
		{"gemini-3-pro-image", 0.002, 0.12, ""},
		{"gemini-2.5-flash-image", 0.0003, 0.03, ChannelModelEndpointImages},
		{"gemini-omni-1.2-flash", 0.0015, 0.012, ""},
		{"gemini-omni-1.1-flash", 0.0015, 0.0175, ""},
		{"gemini-embedding-001", 0.00015, 0, ChannelModelEndpointEmbeddings},
		{"gemini-embedding-2", 0.0002, 0, ChannelModelEndpointEmbeddings},
		{"gemini-decision-1", 0.0001, 0, ""},
		{"gemini-robotics-er-2-preview", 0.001, 0.005, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := details[tt.name]
			if !ok {
				t.Fatal("official model missing from merged catalog")
			}
			if got.InputPrice != tt.input || got.OutputPrice != tt.output || got.PriceUnit != ProviderPriceUnitPer1KTokens || got.Currency != ProviderPriceCurrencyUSD {
				t.Fatalf("unexpected token pricing: %#v", got)
			}
			if got.IsDeleted || got.Description == "" || got.SourceURL != "https://aistudio.google.com/docs/pricing" {
				t.Fatalf("unexpected availability or documentation: %#v", got)
			}
			if tt.endpoint == "" {
				if len(got.SupportedEndpoints) != 0 || !ProviderModelTagsContain(got.Tags, ProviderModelTagNativeAdapterRequired) {
					t.Fatalf("native model received an unverified Router endpoint: %#v", got)
				}
			} else if !slices.Equal(got.SupportedEndpoints, []string{tt.endpoint}) {
				t.Fatalf("endpoints=%#v, want %s", got.SupportedEndpoints, tt.endpoint)
			}
		})
	}

	for _, name := range []string{
		"gemini-2.5-pro", "gemini-2.5-flash", "gemini-4-argon",
		"gemini-3.1-flash-tts-preview", "gemini-2.5-flash-preview-tts", "gemini-2.5-pro-preview-tts",
	} {
		got := details[name]
		if got.Status != ProviderModelStatusDeprecated || got.IsDeleted {
			t.Fatalf("%s lifecycle=%q/%t, want deprecated and still available", name, got.Status, got.IsDeleted)
		}
	}
	for _, name := range []string{
		"gemini-2.5-flash-image-preview", "imagen-4.0-generate-preview-06-06", "veo-3.0-generate-preview",
	} {
		got := details[name]
		if got.Status != ProviderModelStatusDeprecated || !got.IsDeleted {
			t.Fatalf("%s lifecycle=%q/%t, want shut down and hidden", name, got.Status, got.IsDeleted)
		}
	}
	if details["gemini-2.5-flash-lite"].Status != ProviderModelStatusActive {
		t.Fatal("2.5 Flash-Lite remains active under Google's existing-user access restriction")
	}
	for alias, target := range map[string]string{"gemini-2.5-pro": "gemini-3.8-flash", "gemini-2.5-flash": "gemini-3.5-flash-lite"} {
		if details[alias].InputPrice != details[target].InputPrice || details[alias].OutputPrice != details[target].OutputPrice {
			t.Fatalf("%s must use Google's redirected %s rates", alias, target)
		}
	}
}

func TestProviderCatalogRefresh20261203GeminiPricingComponents(t *testing.T) {
	details := providerMigrationDetailsByProvider(t)["google"]
	tests := []struct {
		model, component, condition string
		input, output               float64
	}{
		{"gemini-4-carbon", ProviderModelPriceComponentTextCacheRead, "mode=standard", 0.0002, 0},
		{"gemini-4-neon", ProviderModelPriceComponentTextCacheRead, "mode=standard", 0.00015, 0},
		{"gemini-3.1-pro-preview", ProviderModelPriceComponentText, "mode=standard;prompt_tokens_gt=200000", 0.004, 0.018},
		{"gemini-3.1-pro-preview", ProviderModelPriceComponentTextCacheRead, "mode=standard;prompt_tokens_gt=200000", 0.0004, 0},
		{"gemini-3.1-flash-lite", ProviderModelPriceComponentAudioInput, "mode=standard", 0.0005, 0},
		{"gemini-4-live", ProviderModelPriceComponentRealtimeText, "mode=standard", 0.00075, 0.0045},
		{"gemini-4-live", ProviderModelPriceComponentRealtimeAudio, "mode=standard", 0.003, 0.012},
		{"gemini-nano-banana-2.1", ProviderModelPriceComponentImageGeneration, "mode=standard", 0, 0.03},
		{"gemini-embedding-2", ProviderModelPriceComponentAudioInput, "mode=standard", 0.0065, 0},
	}
	for _, tt := range tests {
		found := false
		for _, got := range details[tt.model].PriceComponents {
			if got.Component != tt.component || got.Condition != tt.condition {
				continue
			}
			found = true
			if got.InputPrice != tt.input || got.OutputPrice != tt.output || got.PriceUnit != ProviderPriceUnitPer1KTokens {
				t.Fatalf("%s/%s pricing=%#v", tt.model, tt.component, got)
			}
		}
		if !found {
			t.Fatalf("%s missing %s/%s", tt.model, tt.component, tt.condition)
		}
	}
}

func TestProviderCatalogRefresh20261203UpgradesExistingGoogleCatalogIdempotently(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	if err := upsertProviderMigrationProvidersWithDB(db, "google"); err != nil {
		t.Fatal(err)
	}
	// Recreate the pre-upgrade price and migration-owned 200K cache tiers.
	if err := db.Model(&ProviderModel{}).Where("provider = ? AND model = ?", "google", "gemini-2.5-pro").Updates(map[string]any{
		"input_price": 0.00125, "output_price": 0.01, "status": ProviderModelStatusActive,
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, condition := range []string{"mode=standard;prompt_tokens_lte=200000", "mode=standard;prompt_tokens_gt=200000"} {
		if err := db.Create(&ProviderModelPriceComponent{
			Provider: "google", Model: "gemini-2.5-pro", Component: ProviderModelPriceComponentTextCacheRead,
			Condition: condition, InputPrice: 0.00025, Source: "migration",
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&ProviderModelPriceComponent{
		Provider: "google", Model: "gemini-2.5-pro", Component: ProviderModelPriceComponentTextCacheRead,
		Condition: "custom_contract=true", InputPrice: 0.00001, Source: "manual",
	}).Error; err != nil {
		t.Fatal(err)
	}
	var modelCount, componentCount int64
	for attempt := 0; attempt < 2; attempt++ {
		if err := refreshGoogleGeminiCatalogWithDB(db); err != nil {
			t.Fatalf("refresh attempt %d: %v", attempt, err)
		}
		var models, components int64
		if err := db.Model(&ProviderModel{}).Count(&models).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&ProviderModelPriceComponent{}).Count(&components).Error; err != nil {
			t.Fatal(err)
		}
		if attempt > 0 && (models != modelCount || components != componentCount) {
			t.Fatal("second refresh changed catalog row counts")
		}
		modelCount, componentCount = models, components
	}
	var alias ProviderModel
	if err := db.First(&alias, "provider = ? AND model = ?", "google", "gemini-2.5-pro").Error; err != nil {
		t.Fatal(err)
	}
	if alias.Status != ProviderModelStatusDeprecated || alias.InputPrice != 0.00075 || alias.OutputPrice != 0.00375 {
		t.Fatalf("legacy alias did not upgrade: %#v", alias)
	}
	var cacheRows []ProviderModelPriceComponent
	if err := db.Where("provider = ? AND model = ? AND component = ?", "google", "gemini-2.5-pro", ProviderModelPriceComponentTextCacheRead).Find(&cacheRows).Error; err != nil {
		t.Fatal(err)
	}
	if len(cacheRows) != 2 {
		t.Fatalf("cache rows=%#v, want new standard rate and preserved manual contract", cacheRows)
	}
	for _, row := range cacheRows {
		if row.Source == "migration" && (row.Condition != "mode=standard" || row.InputPrice != 0.000075) {
			t.Fatalf("stale cache tier survived migration: %#v", row)
		}
	}
	if db.Migrator().HasTable(&ChannelModel{}) {
		t.Fatal("catalog migration unexpectedly created channel models")
	}
	endpoints, err := LoadProviderModelEndpointMapByModelsWithDB(db, "google", []string{"gemini-4-live", "gemini-omni-1.2-flash", "gemini-nano-banana-2.1"})
	if err != nil {
		t.Fatal(err)
	}
	for name, paths := range endpoints {
		if len(paths) != 0 {
			t.Fatalf("native %s gained fallback endpoints %#v", name, paths)
		}
	}
}
