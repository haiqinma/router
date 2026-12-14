package model

import (
	"slices"
	"testing"
)

func TestDeepSeekCatalogRefreshUpgradesExistingModels(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	if err := upsertProviderMigrationProvidersWithDB(db, "deepseek", "openai"); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ProviderModel{}).
		Where("provider = ? AND model IN ?", "deepseek", []string{"deepseek-chat", "deepseek-reasoner"}).
		Update("is_deleted", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ProviderModelPriceComponent{}).
		Where("provider = ? AND model = ? AND component = ?", "deepseek", "deepseek-v4-pro", ProviderModelPriceComponentTextCacheRead).
		Update("input_price", 0.000011).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ProviderModelPriceComponent{}).
		Where("provider = ? AND model = ? AND component = ? AND condition = ?", "openai", "gpt-5.5", ProviderModelPriceComponentTextCacheRead, "").
		Update("input_price", 0.000123).Error; err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := upsertProviderMigrationProvidersWithDB(db, "deepseek"); err != nil {
			t.Fatal(err)
		}
	}
	catalog, err := LoadProviderModelDetailsMapForProviders(db, []string{"deepseek"})
	if err != nil {
		t.Fatal(err)
	}
	byModel := make(map[string]ProviderModelDetail)
	for _, detail := range catalog["deepseek"] {
		byModel[detail.Model] = detail
	}

	activeEndpoints := []string{ChannelModelEndpointChat, ChannelModelEndpointResponses, ChannelModelEndpointMessages}
	aliasEndpoints := []string{ChannelModelEndpointChat, ChannelModelEndpointMessages}
	tests := []struct {
		name, status         string
		vision               bool
		input, output, cache float64
		endpoints            []string
	}{
		{"deepseek-flash", ProviderModelStatusActive, true, 0.0003, 0.0012, 0.000006, activeEndpoints},
		{"deepseek-v4-pro", ProviderModelStatusActive, false, 0.00132, 0.00396, 0.000044, activeEndpoints},
		{"deepseek-v4-flash", ProviderModelStatusDeprecated, true, 0.0003, 0.0012, 0.000006, aliasEndpoints},
		{"deepseek-v4-flash-vision-exp", ProviderModelStatusDeprecated, true, 0.0003, 0.0012, 0.000006, aliasEndpoints},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := byModel[tt.name]
			if got.Status != tt.status || got.IsDeleted || !slices.Equal(got.SupportedEndpoints, tt.endpoints) {
				t.Fatalf("unexpected lifecycle or endpoints: %#v", got)
			}
			if got.Type != ProviderModelTypeText ||
				ProviderModelTagsContain(got.Tags, ProviderModelTagVision) != tt.vision ||
				!ProviderModelTagsContain(got.Tags, ProviderModelTagReasoning) ||
				!ProviderModelTagsContain(got.Tags, ProviderModelTagToolCalling) {
				t.Fatalf("unexpected capabilities: %#v", got.Tags)
			}
			if got.InputPrice != tt.input || got.OutputPrice != tt.output ||
				got.PriceUnit != ProviderPriceUnitPer1KTokens || got.Currency != ProviderPriceCurrencyUSD {
				t.Fatalf("unexpected pricing: %#v", got)
			}
			if len(got.PriceComponents) != 1 {
				t.Fatalf("want one cache component, got %#v", got.PriceComponents)
			}
			cache := got.PriceComponents[0]
			if cache.Component != ProviderModelPriceComponentTextCacheRead || cache.Condition != "" ||
				cache.InputPrice != tt.cache || cache.PriceUnit != ProviderPriceUnitPer1KTokens || cache.Currency != ProviderPriceCurrencyUSD {
				t.Fatalf("unexpected cache pricing: %#v", cache)
			}
		})
	}
	retired := []string{"deepseek-chat", "deepseek-reasoner"}
	for _, name := range retired {
		if got := byModel[name]; got.Status != ProviderModelStatusDeprecated || !got.IsDeleted {
			t.Fatalf("%s still appears in the catalog: %#v", name, got)
		}
	}
	endpoints, err := LoadProviderModelEndpointMapByModelsWithDB(db, "deepseek", retired)
	if err != nil || len(endpoints) != 0 {
		t.Fatalf("retired model endpoint lookup = %#v, %v", endpoints, err)
	}
	var unrelatedCache ProviderModelPriceComponent
	if err := db.First(&unrelatedCache, "provider = ? AND model = ? AND component = ? AND condition = ?",
		"openai", "gpt-5.5", ProviderModelPriceComponentTextCacheRead, "").Error; err != nil {
		t.Fatal(err)
	}
	if unrelatedCache.InputPrice != 0.000123 {
		t.Fatalf("refresh modified another provider's cache price: %#v", unrelatedCache)
	}
}
