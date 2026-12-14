package model

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/yeying-community/router/common/random"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func newTokenPricingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newProviderMigrationTestDB(t)
	if err := db.AutoMigrate(&ProviderModel{}, &ChannelModel{}, &ProviderModelPriceComponent{}, &ChannelModelPriceComponent{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestTokenPricingMigrationConvertsAllPriceTablesAndPreservesInheritance(t *testing.T) {
	db := newTokenPricingTestDB(t)
	providers := []ProviderModel{
		{Provider: "openai", Model: "text", InputPrice: 0.0003, OutputPrice: 0.0012, PriceUnit: ProviderPriceUnitPer1KTokens},
		{Provider: "openai", Model: "canonical", InputPrice: 3, OutputPrice: 12, PriceUnit: ProviderPriceUnitPer1MTokens},
		{Provider: "openai", Model: "image", InputPrice: 0.04, PriceUnit: ProviderPriceUnitPerImage},
	}
	if err := db.Create(&providers).Error; err != nil {
		t.Fatal(err)
	}
	input := 0.0006
	channels := []ChannelModel{
		{ChannelId: "partial", Model: "alias", UpstreamModel: "text", InputPrice: &input},
		{ChannelId: "inherited", Provider: "openai", Model: "text"},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	// Explicit empty units are legacy rows, whereas new inserts use the schema default.
	for _, table := range []string{ProviderModelPriceComponentsTableName, ChannelModelPriceComponentsTableName} {
		row := map[string]any{"model": "text", "component": ProviderModelPriceComponentTextCacheRead, "condition": "prompt_tokens>200000", "input_price": 0.000006, "output_price": 0.0, "price_unit": "", "currency": "USD"}
		if table == ProviderModelPriceComponentsTableName {
			row["provider"] = "openai"
		} else {
			row["channel_id"] = "partial"
		}
		if err := db.Table(table).Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := db.Transaction(migrateTokenPricingPerMillion); err != nil {
			t.Fatal(err)
		}
		var text, canonical, image ProviderModel
		db.Where("model = ?", "text").Take(&text)
		db.Where("model = ?", "canonical").Take(&canonical)
		db.Where("model = ?", "image").Take(&image)
		if text.InputPrice != 0.3 || text.OutputPrice != 1.2 || text.PriceUnit != ProviderPriceUnitPer1MTokens {
			t.Fatalf("text = %+v", text)
		}
		if canonical.InputPrice != 3 || canonical.OutputPrice != 12 || image.InputPrice != 0.04 || image.PriceUnit != ProviderPriceUnitPerImage {
			t.Fatalf("canonical=%+v image=%+v", canonical, image)
		}
		var partial, inherited ChannelModel
		db.Where("channel_id = ?", "partial").Take(&partial)
		db.Where("channel_id = ?", "inherited").Take(&inherited)
		if partial.InputPrice == nil || *partial.InputPrice != 0.6 || partial.OutputPrice != nil || partial.PriceUnit != ProviderPriceUnitPer1MTokens {
			t.Fatalf("partial = %+v", partial)
		}
		if inherited.InputPrice != nil || inherited.OutputPrice != nil || inherited.PriceUnit != ProviderPriceUnitPer1MTokens {
			t.Fatalf("inherited = %+v", inherited)
		}
		for _, table := range []string{ProviderModelPriceComponentsTableName, ChannelModelPriceComponentsTableName} {
			var row ProviderModelPriceComponent
			if err := db.Table(table).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			if row.InputPrice != 0.006 || row.PriceUnit != ProviderPriceUnitPer1MTokens || row.Condition != "prompt_tokens>200000" {
				t.Fatalf("%s = %+v", table, row)
			}
		}
	}
}

func TestTokenPricingMigrationRollsBackAndRetries(t *testing.T) {
	db := newTokenPricingTestDB(t)
	if err := db.Create(&ProviderModel{Provider: "p", Model: "valid", InputPrice: 0.001, PriceUnit: ProviderPriceUnitPer1KTokens}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ChannelModel{ChannelId: "bad-channel", Model: "bad-model", PriceUnit: "per_unknown"}).Error; err != nil {
		t.Fatal(err)
	}
	migrations := []versionedMigration{{Version: "test_per_million", Up: migrateTokenPricingPerMillion}}
	err := runVersionedMigrations(db, migrationScopeMain, migrations)
	if err == nil || !strings.Contains(err.Error(), "bad-channel") {
		t.Fatalf("expected identifiable error, got %v", err)
	}
	var price ProviderModel
	db.Take(&price)
	if price.InputPrice != 0.001 || price.PriceUnit != ProviderPriceUnitPer1KTokens {
		t.Fatalf("partial conversion persisted: %+v", price)
	}
	var count int64
	db.Model(&SchemaMigration{}).Count(&count)
	if count != 0 {
		t.Fatalf("failed migration recorded: %d", count)
	}
	if err := db.Model(&ChannelModel{}).Where("channel_id = ?", "bad-channel").Update("price_unit", ProviderPriceUnitPer1KTokens).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := runVersionedMigrations(db, migrationScopeMain, migrations); err != nil {
			t.Fatal(err)
		}
	}
	db.Take(&price)
	db.Model(&SchemaMigration{}).Count(&count)
	if price.InputPrice != 1 || count != 1 {
		t.Fatalf("retry price=%+v versions=%d", price, count)
	}
}

func TestTokenPricingMigrationRejectsAmbiguousInheritedUnit(t *testing.T) {
	db := newTokenPricingTestDB(t)
	providers := []ProviderModel{
		{Provider: "a", Model: "shared", PriceUnit: ProviderPriceUnitPer1KTokens},
		{Provider: "b", Model: "shared", PriceUnit: ProviderPriceUnitPerRequest},
	}
	if err := db.Create(&providers).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ChannelModel{ChannelId: "ambiguous", Model: "shared"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(migrateTokenPricingPerMillion); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("error = %v", err)
	}
}

func TestProviderPriceStorageCanonicalizesLegacyAndNewInputsEqually(t *testing.T) {
	for _, unit := range []string{ProviderPriceUnitPer1KTokens, ProviderPriceUnitPer1MTokens} {
		input, output := 0.0003, 0.0012
		if unit == ProviderPriceUnitPer1MTokens {
			input, output = 0.3, 1.2
		}
		store := BuildProviderModelStoreRows("openai", []ProviderModelDetail{{Model: "text", InputPrice: input, OutputPrice: output, PriceUnit: unit, PriceComponents: []ProviderModelPriceComponentDetail{{Component: ProviderModelPriceComponentTextCacheRead, InputPrice: input, PriceUnit: unit}}}}, 1)
		rows, components := store.Models, store.PriceComponents
		if len(rows) != 1 || rows[0].InputPrice != 0.3 || rows[0].OutputPrice != 1.2 || rows[0].PriceUnit != ProviderPriceUnitPer1MTokens {
			t.Fatalf("rows = %+v", rows)
		}
		if len(components) != 1 || components[0].InputPrice != 0.3 || components[0].PriceUnit != ProviderPriceUnitPer1MTokens {
			t.Fatalf("components = %+v", components)
		}
	}
}

func TestPostgresMillionTokenStartup(t *testing.T) {
	raw := os.Getenv("ROUTER_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("set ROUTER_TEST_POSTGRES_URL for PostgreSQL startup migration tests")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("expected PostgreSQL test URL")
	}
	root, err := gorm.Open(postgres.Open(raw), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	rootPool, _ := root.DB()
	t.Cleanup(func() { rootPool.Close() })
	schema := "router_price_test_" + random.GetUUID()
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	})
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	t.Cleanup(func() { pool.Close() })
	for i := 0; i < 2; i++ {
		if err := runMainVersionedMigrations(db); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{ProviderModelsTableName, ChannelModelsTableName, ProviderModelPriceComponentsTableName, ChannelModelPriceComponentsTableName} {
			var count int64
			if err := db.Table(table).Where("price_unit = ?", ProviderPriceUnitPer1KTokens).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Fatalf("%s retains %d legacy prices", table, count)
			}
		}
		var model ProviderModel
		if err := db.Where("provider = ? AND model = ?", "openai", "gpt-5.4").Take(&model).Error; err != nil {
			t.Fatal(err)
		}
		if model.PriceUnit != ProviderPriceUnitPer1MTokens || model.InputPrice != 2.5 || model.OutputPrice != 15 {
			t.Fatalf("fresh startup price = %+v", model)
		}
	}
}
