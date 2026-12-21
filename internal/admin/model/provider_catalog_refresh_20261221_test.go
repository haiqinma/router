package model

import (
	"slices"
	"testing"

	relaychannel "github.com/yeying-community/router/internal/relay/channel"
)

func TestProviderCatalogRefresh20261221MiniMaxModels(t *testing.T) {
	details := providerMigrationDetailsByProvider(t)["minimax"]
	active := map[string]struct {
		input, output, cache float64
	}{
		"MiniMax-M4":           {0.8, 3.1, 0.05},
		"MiniMax-M4-Highspeed": {1.6, 6.2, 0.1},
		"MiniMax-M3.1-Flash":   {0.15, 0.6, 0.015},
	}
	for name, want := range active {
		got, ok := details[name]
		if !ok {
			t.Fatalf("%s missing from MiniMax catalog", name)
		}
		if got.Status != ProviderModelStatusActive || got.IsDeleted || got.Type != ProviderModelTypeText {
			t.Errorf("%s lifecycle/type = %q/%t/%q", name, got.Status, got.IsDeleted, got.Type)
		}
		if !slices.Equal(got.SupportedEndpoints, []string{ChannelModelEndpointChat, ChannelModelEndpointResponses, ChannelModelEndpointMessages}) {
			t.Errorf("%s endpoints = %#v", name, got.SupportedEndpoints)
		}
		if got.InputPrice != want.input || got.OutputPrice != want.output ||
			got.PriceUnit != ProviderPriceUnitPer1MTokens || got.Currency != ProviderPriceCurrencyUSD {
			t.Errorf("%s pricing = %#v", name, got)
		}
		if !ProviderModelTagsContain(got.Tags, ProviderModelTagReasoning) ||
			!ProviderModelTagsContain(got.Tags, ProviderModelTagToolCalling) {
			t.Errorf("%s capabilities = %#v", name, got.Tags)
		}
		if len(got.PriceComponents) != 1 ||
			got.PriceComponents[0].Component != ProviderModelPriceComponentTextCacheRead ||
			got.PriceComponents[0].InputPrice != want.cache ||
			got.PriceComponents[0].PriceUnit != ProviderPriceUnitPer1MTokens {
			t.Errorf("%s cache pricing = %#v", name, got.PriceComponents)
		}
	}
	if got := details["MiniMax-M3"]; got.Status != ProviderModelStatusActive || got.IsDeleted {
		t.Errorf("MiniMax-M3 lifecycle = %q deleted=%t", got.Status, got.IsDeleted)
	}
	for _, name := range []string{
		"MiniMax-M2",
		"MiniMax-M2.1",
		"MiniMax-M2.1-highspeed",
		"MiniMax-M2.5",
		"MiniMax-M2.5-highspeed",
		"MiniMax-M2.7",
		"MiniMax-M2.7-highspeed",
	} {
		if got := details[name]; got.Status != ProviderModelStatusDeprecated || !got.IsDeleted {
			t.Errorf("%s lifecycle = %q deleted=%t", name, got.Status, got.IsDeleted)
		}
	}
}

func TestProviderCatalogRefresh20261221MiniMaxMigrationIsIdempotent(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	if err := db.AutoMigrate(&ProviderModel{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []ProviderModel{
		{Provider: "minimax", Model: "MiniMax-M3.1-Flash", Source: "migration", InputPrice: 99, PriceUnit: ProviderPriceUnitPer1KTokens},
		{Provider: "openai", Model: "unrelated-model", Source: "manual", InputPrice: 42, PriceUnit: ProviderPriceUnitPer1MTokens},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	var migration *versionedMigration
	for _, candidate := range mainVersionedMigrations() {
		if candidate.Version == "202612211200_refresh_minimax_m4_catalog" {
			migration = &candidate
			break
		}
	}
	if migration == nil {
		t.Fatal("MiniMax M4 versioned migration is not registered")
	}
	for range 2 {
		if err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{*migration}); err != nil {
			t.Fatal(err)
		}
	}
	if err := migration.Up(db); err != nil {
		t.Fatalf("reapplying MiniMax catalog refresh: %v", err)
	}
	catalog, err := LoadProviderModelDetailsMapForProviders(db, []string{"minimax"})
	if err != nil {
		t.Fatal(err)
	}
	byModel := make(map[string]ProviderModelDetail, len(catalog["minimax"]))
	for _, detail := range catalog["minimax"] {
		byModel[detail.Model] = detail
	}
	if got := byModel["MiniMax-M4"]; got.Status != ProviderModelStatusActive || got.InputPrice != 0.8 || got.OutputPrice != 3.1 {
		t.Fatalf("MiniMax-M4 persisted catalog = %#v", got)
	}
	if got := byModel["MiniMax-M3.1-Flash"]; got.InputPrice != 0.15 || got.PriceUnit != ProviderPriceUnitPer1MTokens {
		t.Fatalf("existing Flash model was not upgraded: %#v", got)
	}
	if got := byModel["MiniMax-M2.7"]; got.Status != ProviderModelStatusDeprecated || !got.IsDeleted {
		t.Fatalf("MiniMax-M2.7 persisted lifecycle = %#v", got)
	}
	var modelCount, componentCount int64
	if err := db.Model(&ProviderModel{}).Where("provider = ? AND model = ?", "minimax", "MiniMax-M4").Count(&modelCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ProviderModelPriceComponent{}).Where("provider = ? AND model = ?", "minimax", "MiniMax-M4").Count(&componentCount).Error; err != nil {
		t.Fatal(err)
	}
	if modelCount != 1 || componentCount != 1 {
		t.Fatalf("MiniMax-M4 rows = %d model(s), %d price components", modelCount, componentCount)
	}
	var unrelated ProviderModel
	if err := db.First(&unrelated, "provider = ? AND model = ?", "openai", "unrelated-model").Error; err != nil {
		t.Fatal(err)
	}
	if unrelated.InputPrice != 42 || unrelated.Source != "manual" {
		t.Fatalf("refresh changed another provider: %#v", unrelated)
	}
	if db.Migrator().HasTable(&ChannelModel{}) {
		t.Fatal("catalog migration must not create or enable channel models")
	}
}

func TestMiniMaxTextEndpointMigrationUpgradesExistingCatalog(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	var migrations []versionedMigration
	for _, migration := range mainVersionedMigrations() {
		if migration.Version == "202612211200_refresh_minimax_m4_catalog" || migration.Version == "202612211600_enable_minimax_text_endpoints" {
			migrations = append(migrations, migration)
		}
	}
	if len(migrations) != 2 {
		t.Fatal("MiniMax migrations missing")
	}
	if err := runVersionedMigrations(db, migrationScopeMain, migrations[:1]); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ProviderModel{}).Where("provider = ? AND model IN ?", "minimax", []string{"MiniMax-M4", "MiniMax-M4-Highspeed", "MiniMax-M3.1-Flash", "MiniMax-M3"}).Update("supported_endpoints", `["/v1/chat/completions"]`).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := runVersionedMigrations(db, migrationScopeMain, migrations); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrations[1].Up(db); err != nil {
		t.Fatal(err)
	}
	catalog, err := LoadProviderModelDetailsMapForProviders(db, []string{"minimax"})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range catalog["minimax"] {
		if row.Model != "MiniMax-M4" && row.Model != "MiniMax-M4-Highspeed" && row.Model != "MiniMax-M3.1-Flash" && row.Model != "MiniMax-M3" {
			continue
		}
		if !slices.Equal(row.SupportedEndpoints, []string{ChannelModelEndpointChat, ChannelModelEndpointResponses, ChannelModelEndpointMessages}) {
			t.Errorf("%s endpoints = %v", row.Model, row.SupportedEndpoints)
		}
		for _, endpoint := range row.SupportedEndpoints {
			if !IsChannelModelEndpointRouteSupported(relaychannel.Minimax, row.Type, endpoint) {
				t.Errorf("MiniMax %s route unsupported", endpoint)
			}
		}
	}
	if db.Migrator().HasTable(&ChannelModelEndpoint{}) || db.Migrator().HasTable(&ChannelModel{}) {
		t.Fatal("catalog migration must not change channel endpoint configuration")
	}
}
