package model

import (
	"testing"

	"github.com/yeying-community/router/common/config"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestNormalizeBillingCurrencyCode(t *testing.T) {
	tests := map[string]string{
		"":    BillingCurrencyCodeUSD,
		"usd": BillingCurrencyCodeUSD,
		"USD": BillingCurrencyCodeUSD,
		"rmb": BillingCurrencyCodeCNY,
		"cny": BillingCurrencyCodeCNY,
		"eur": "EUR",
	}
	for input, want := range tests {
		if got := normalizeBillingCurrencyCode(input); got != want {
			t.Fatalf("normalizeBillingCurrencyCode(%q)=%q, want %q", input, got, want)
		}
	}
}

func TestDefaultBillingCurrenciesUseFixedYYCBaseline(t *testing.T) {
	rows := defaultBillingCurrencies()
	if len(rows) != 3 {
		t.Fatalf("defaultBillingCurrencies len=%d, want 3", len(rows))
	}

	byCode := make(map[string]BillingCurrency, len(rows))
	for _, row := range rows {
		byCode[row.Code] = row
	}

	if got := byCode[BillingCurrencyCodeYYC].ChargeRate; got != defaultYYCChargeRate {
		t.Fatalf("YYC charge_rate=%v, want %v", got, defaultYYCChargeRate)
	}
	if got := byCode[BillingCurrencyCodeYYC].MinorUnit; got != defaultYYCMinorUnit {
		t.Fatalf("YYC minor_unit=%v, want %v", got, defaultYYCMinorUnit)
	}
	if got := byCode[BillingCurrencyCodeUSD].ChargeRate; got != config.YYCPerUSD {
		t.Fatalf("USD charge_rate=%v, want 1000000", got)
	}
	if got := byCode[BillingCurrencyCodeUSD].MinorUnit; got != defaultFiatMinorUnit {
		t.Fatalf("USD minor_unit=%v, want %v", got, defaultFiatMinorUnit)
	}
	if got := byCode[BillingCurrencyCodeCNY].ChargeRate; got != defaultCNYChargeRate {
		t.Fatalf("CNY charge_rate=%v, want %v", got, defaultCNYChargeRate)
	}
	if got := byCode[BillingCurrencyCodeCNY].MinorUnit; got != defaultFiatMinorUnit {
		t.Fatalf("CNY minor_unit=%v, want %v", got, defaultFiatMinorUnit)
	}
}

func TestMigrateBillingCurrencyChargeRateCopiesLegacyYYCPerUnit(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE billing_currencies (
			code varchar(16) PRIMARY KEY,
			name varchar(64) NOT NULL DEFAULT '',
			symbol varchar(16) NOT NULL DEFAULT '',
			minor_unit bigint NOT NULL DEFAULT 6,
			yyc_per_unit double precision NOT NULL DEFAULT 0,
			status bigint NOT NULL DEFAULT 1,
			source varchar(64) NOT NULL DEFAULT 'system_default',
			created_at bigint NOT NULL DEFAULT 0,
			updated_at bigint NOT NULL DEFAULT 0
		)
	`).Error; err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO billing_currencies
			(code, name, symbol, minor_unit, yyc_per_unit, status, source, created_at, updated_at)
		VALUES
			('USD', 'US Dollar', '$', 6, 500000, 1, 'system_default', 1, 1),
			('CNY', 'Chinese Yuan', '¥', 6, 72000, 1, 'manual', 1, 1),
			('YYC', 'Yeying Coin', 'Ɏ', 0, 1, 1, 'system_default', 1, 1)
	`).Error; err != nil {
		t.Fatalf("insert legacy rows: %v", err)
	}

	if err := migrateBillingCurrencyChargeRateWithDB(db); err != nil {
		t.Fatalf("migrate charge rate: %v", err)
	}

	rows := make([]struct {
		Code       string
		ChargeRate float64
	}, 0)
	if err := db.Raw("SELECT code, charge_rate FROM billing_currencies ORDER BY code").Scan(&rows).Error; err != nil {
		t.Fatalf("load rows: %v", err)
	}
	byCode := make(map[string]float64, len(rows))
	for _, row := range rows {
		byCode[row.Code] = row.ChargeRate
	}
	if got := byCode[BillingCurrencyCodeUSD]; got != 500000 {
		t.Fatalf("USD charge_rate=%v, want 500000", got)
	}
	if got := byCode[BillingCurrencyCodeCNY]; got != 72000 {
		t.Fatalf("CNY charge_rate=%v, want 72000", got)
	}
	if got := byCode[BillingCurrencyCodeYYC]; got != 1 {
		t.Fatalf("YYC charge_rate=%v, want 1", got)
	}
}

func TestMigrateBillingCurrencyChargeRateHandlesCurrentBaselineSchema(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&BillingCurrency{}); err != nil {
		t.Fatalf("create current baseline schema: %v", err)
	}
	if db.Migrator().HasColumn(BillingCurrenciesTableName, "yyc_per_unit") {
		t.Fatal("current baseline unexpectedly contains legacy yyc_per_unit column")
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := migrateBillingCurrencyChargeRateWithDB(tx); err != nil {
			return err
		}
		return tx.Create(&BillingCurrency{
			Code:       "USD",
			Name:       "US Dollar",
			ChargeRate: 500000,
			Status:     BillingCurrencyStatusEnabled,
			Source:     BillingCurrencySourceSystemDefault,
		}).Error
	}); err != nil {
		t.Fatalf("migration left the current-schema transaction unusable: %v", err)
	}
}

func TestFixedBillingRatesAndEditableFiat(t *testing.T) {
	db, _ := prepareYYCLedgerPreflightDBs(t, t.Name())
	billingCurrencyIndexLock.RLock()
	old := billingCurrencyCache
	billingCurrencyIndexLock.RUnlock()
	t.Cleanup(func() {
		billingCurrencyIndexLock.Lock()
		billingCurrencyCache = old
		billingCurrencyIndexLock.Unlock()
	})
	for code, rate := range map[string]float64{"usd": 1_000_000, "YYC": 1} {
		if err := DeleteBillingCurrencyWithDB(db, code); err == nil {
			t.Fatal("deleted fixed currency", code)
		}
		for _, mutate := range []func(*BillingCurrency){
			func(row *BillingCurrency) { row.Status = BillingCurrencyStatusDisabled },
			func(row *BillingCurrency) { row.ChargeRate /= 2 },
		} {
			if _, err := UpdateBillingCurrencyWithDB(db, code, func(row BillingCurrency) (BillingCurrency, error) { mutate(&row); return row, nil }); err == nil {
				t.Fatal("modified fixed currency", code)
			}
		}
		if _, err := UpdateBillingCurrencyWithDB(db, code, func(row BillingCurrency) (BillingCurrency, error) { row.Name = "updated"; return row, nil }); err != nil {
			t.Fatal(err)
		}
		if got, err := GetBillingCurrencyChargeRate(code); err != nil || got != rate {
			t.Fatalf("%s rate %v, err %v", code, got, err)
		}
	}
	if _, err := CreateBillingCurrencyWithDB(db, BillingCurrency{Code: "CNY", Name: "Yuan", Status: BillingCurrencyStatusEnabled, ChargeRate: 142000}); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateBillingCurrencyWithDB(db, "cny", func(row BillingCurrency) (BillingCurrency, error) { row.ChargeRate = 143000; return row, nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := GetBillingCurrencyChargeRate("CNY"); err != nil || got != 143000 {
		t.Fatalf("CNY rate %v, err %v", got, err)
	}
	if err := db.Model(&BillingCurrency{}).Where("code = ?", "USD").Update("charge_rate", 500000).Error; err != nil {
		t.Fatal(err)
	}
	if err := SyncBillingCurrencyCatalogWithDB(db); err != nil {
		t.Fatal(err)
	}
	if got, err := GetBillingCurrencyChargeRate("USD"); err != nil || got != 1000000 {
		t.Fatalf("stale USD rate %v, err %v", got, err)
	}
	var persisted BillingCurrency
	if err := db.First(&persisted, "code = ?", "USD").Error; err != nil || persisted.ChargeRate != 500000 {
		t.Fatalf("catalog reload modified persisted rate: %+v %v", persisted, err)
	}
}

func TestDropRetiredRateRequiresCutoverAndPreservesChargeRate(t *testing.T) {
	db, _ := prepareYYCLedgerPreflightDBs(t, t.Name())
	if err := dropRetiredBillingCurrencyRate(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ALTER TABLE billing_currencies ADD COLUMN yyc_per_unit double precision DEFAULT 500000").Error; err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if err := tx.Where("version = ?", yycMainCutoverMigration).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := dropRetiredBillingCurrencyRate(tx); err == nil {
		t.Fatal("dropped old column before cutover")
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := dropRetiredBillingCurrencyRate(db); err != nil {
			t.Fatal(err)
		}
	}
	if has, err := billingCurrencyColumnExistsWithDB(db, "yyc_per_unit"); err != nil || has {
		t.Fatalf("old column: %t %v", has, err)
	}
	var usd BillingCurrency
	if err := db.First(&usd, "code = ?", "USD").Error; err != nil || usd.ChargeRate != 1000000 {
		t.Fatalf("current rate changed: %+v %v", usd, err)
	}
}
