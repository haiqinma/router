package billing

import (
	"math"
	"testing"
	"time"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestCachedCostFloorUnits(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	if err := db.AutoMigrate(&model.ChannelProcurementBatch{}, &model.ChannelModelCostRate{}, &model.BillingCurrency{}, &model.ChannelModel{}); err != nil {
		t.Fatal(err)
	}
	prevDB := model.DB
	prevEnabled, prevTTL := config.BillingServiceCostRateFloorEnabled, config.BillingServiceCostRateFloorTTLSeconds
	prevPolicy := CurrentPricingPolicy()
	defer func() {
		model.DB = prevDB
		config.BillingServiceCostRateFloorEnabled, config.BillingServiceCostRateFloorTTLSeconds = prevEnabled, prevTTL
		config.BillingTargetMargin, config.BillingRiskBuffer = prevPolicy.TargetMargin, prevPolicy.RiskBuffer
		if err := db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.BillingCurrency{}).Error; err != nil {
			t.Error(err)
		}
		if err := model.SyncBillingCurrencyCatalogWithDB(db); err != nil {
			t.Error(err)
		}
	}()
	model.DB = db
	config.BillingServiceCostRateFloorTTLSeconds = 600
	config.BillingTargetMargin, config.BillingRiskBuffer = 0, 0
	if err := db.Create(&[]model.BillingCurrency{
		{Code: "CNY", ChargeRate: 70000, Status: 1},
		{Code: "USD", ChargeRate: config.YYCPerUSD, Status: 1},
		{Code: "YYC", ChargeRate: 1, Status: 1},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := model.SyncBillingCurrencyCatalogWithDB(db); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	for _, tc := range []struct {
		name, unit, currency string
		price                float64
		disabled, free       bool
		expiry               int64
		want                 int64
	}{
		{name: "CNY below sale", unit: "image", currency: "CNY", price: 0.01, want: 1400},
		{name: "CNY above sale", unit: "image", currency: "CNY", price: 0.03, want: 2100},
		{name: "USD equivalent cost", unit: "image", currency: "USD", price: 0.0021, want: 2100},
		{name: "YYC direct", unit: "image", currency: "YYC", price: 2100, want: 2100},
		{name: "currency capacity uses amount", unit: "cny_equivalent", currency: "YYC", price: 105000, want: 2100},
		{name: "tokens include cache once", unit: model.ProviderPriceUnitPer1MTokens, currency: "YYC", price: 2000000, want: 2200},
		{name: "disabled", unit: "image", currency: "CNY", price: 0.03, disabled: true, want: 1400},
		{name: "free", unit: "image", currency: "CNY", price: 0.03, free: true, want: 0},
		{name: "expired", unit: "image", currency: "CNY", price: 0.03, expiry: now - 1, want: 1400},
		{name: "unit mismatch", unit: "second", currency: "CNY", price: 0.03, want: 1400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config.BillingServiceCostRateFloorEnabled = !tc.disabled
			rate, err := model.GetBillingCurrencyChargeRate(tc.currency)
			if err != nil {
				t.Fatal(err)
			}
			quote := model.ChannelModelCostRate{Model: "example", UnitCostYyc: tc.price * rate, UnitCostOriginal: tc.price, Currency: tc.currency, FXRate: rate, Confidence: "actual", AsOf: now - 5, ValidUntil: tc.expiry, CapacityUnit: tc.unit}
			if err := model.ReplaceChannelModelCostRatesWithDB(db, "ch", []model.ChannelModelCostRate{quote}); err != nil {
				t.Fatal(err)
			}
			ratio := 1.0
			if tc.free {
				ratio = 0
			}
			snap, err := ComputeImagePerImageBillingSnapshot(1, 1, model.ResolvedModelPricing{InputPrice: 0.02, Currency: "CNY", PriceUnit: model.ProviderPriceUnitPerImage}, ratio)
			if err != nil {
				t.Fatal(err)
			}
			if tc.unit == model.ProviderPriceUnitPer1MTokens {
				snap.PriceUnit = tc.unit
				snap.InputQuantity, snap.OutputQuantity = 1000, 100
				snap.CacheReadQuantity, snap.CacheWriteQuantity = 250, 150
			}
			if err := ApplyEstimatedProcurementCostFloor(&snap, "ch", "example"); err != nil {
				t.Fatal(err)
			}
			if snap.ChargeAmount != tc.want {
				t.Errorf("charge=%d, want %d YYC", snap.ChargeAmount, tc.want)
			}
			if tc.want == 2100 && math.Abs(snap.PricingDecision.CostFloor.Amount-0.03) > 1e-12 {
				t.Errorf("floor=%+v, want 0.03 CNY", snap.PricingDecision.CostFloor)
			}
		})
	}
}
