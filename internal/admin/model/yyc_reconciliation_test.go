package model

import (
	"testing"

	"gorm.io/gorm"
)

func seedYYCSubscriptionProduct(t *testing.T, db *gorm.DB, version int16, limit int64) {
	t.Helper()
	pkg := ServicePackage{Id: "sub-package", Name: "YYC daily", GroupID: "group-1", QuotaMetric: ServicePackageQuotaMetricYYC, PeriodType: ServicePackagePeriodDaily, PeriodLimit: limit, DailyQuotaLimit: limit, PackageEmergencyQuotaLimit: 50, QuotaResetTimezone: "UTC", SalePrice: 9, DurationDays: 30, YYCVersion: version, Enabled: true}
	if err := db.Create(&pkg).Error; err != nil {
		t.Fatal(err)
	}
	product, err := entitlementProductFromServicePackage(pkg)
	if err != nil {
		t.Fatal(err)
	}
	product.YYCVersion = version
	if err := db.Create(&product).Error; err != nil {
		t.Fatal(err)
	}
}

func TestYYCSubscriptionProductRepairAndRename(t *testing.T) {
	db, logDB := prepareYYCLedgerPreflightDBs(t, t.Name())
	if err := db.AutoMigrate(&GroupCatalog{}, &GroupModel{}, &ServicePackageVisibleUser{}, &EntitlementProductVisibleUser{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&GroupCatalog{Id: "group-1", Name: "default", Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	seedYYCSubscriptionProduct(t, db, 2, 20_000_000)
	if err := db.Model(&EntitlementProduct{}).Where("id = ?", "sub-package").Update("period_limit", 10_000_000).Error; err != nil {
		t.Fatal(err)
	}
	if before := BuildYYCLedgerPreflight(db, logDB, 1000000); before.PreparationReady || before.SubscriptionProductMismatches != 1 {
		t.Fatalf("expected stale product: %+v", before)
	}
	for i := 0; i < 2; i++ {
		if err := repairYYCSubscriptionProductLimits(db); err != nil {
			t.Fatal(err)
		}
	}
	row, err := GetEntitlementProductByIDWithDB(db, "sub-package")
	if err != nil {
		t.Fatal(err)
	}
	if row.PeriodLimit != 20_000_000 || row.QuotaAmount != 20_000_000 {
		t.Fatalf("product has stale limits: %+v", row)
	}
	row.Name = "renamed"
	if _, err := UpdateEntitlementProductWithDB(db, row); err != nil {
		t.Fatal(err)
	}
	var pkg ServicePackage
	if err := db.First(&pkg, "id = ?", row.Id).Error; err != nil {
		t.Fatal(err)
	}
	if pkg.PeriodLimit != 20_000_000 || pkg.DailyQuotaLimit != 20_000_000 || pkg.PackageEmergencyQuotaLimit != 50 || pkg.QuotaResetTimezone != "UTC" || pkg.Name != row.Name {
		t.Fatalf("rename changed package limits: %+v", pkg)
	}
	if after := BuildYYCLedgerPreflight(db, logDB, 1000000); !after.PreparationReady || after.SubscriptionProductMismatches != 0 {
		t.Fatalf("unexpected preflight after repair: %+v", after)
	}
	pkg.PackageEmergencyQuotaLimit = 0
	pkg.QuotaResetTimezone = "Asia/Shanghai"
	updated, err := updateServicePackageWithDB(db, pkg)
	if err != nil || updated.PackageEmergencyQuotaLimit != 0 || updated.QuotaResetTimezone != "Asia/Shanghai" {
		t.Fatalf("direct package edit failed: %+v %v", updated, err)
	}

}

func TestYYCRepairOnlyMatchesExactCutoverPattern(t *testing.T) {
	db, _ := prepareYYCLedgerPreflightDBs(t, t.Name())
	seedYYCSubscriptionProduct(t, db, 2, 200)
	for _, tc := range []struct {
		field string
		value any
	}{
		{"group_id", "another"}, {"quota_metric", ServicePackageQuotaMetricRequestCount}, {"period_type", ServicePackagePeriodMonthly}, {"quota_currency", "USD"}, {"kind", EntitlementProductKindBalance}, {"yyc_version", 1}, {"quota_amount", 180}, {"period_limit", 120},
	} {
		t.Run(tc.field, func(t *testing.T) {
			tx := db.Begin()
			defer tx.Rollback()
			values := map[string]any{"period_limit": 100}
			values[tc.field] = tc.value
			if err := tx.Model(&EntitlementProduct{}).Where("id = ?", "sub-package").Updates(values).Error; err != nil {
				t.Fatal(err)
			}
			var before EntitlementProduct
			if err := tx.First(&before).Error; err != nil {
				t.Fatal(err)
			}
			if err := repairYYCSubscriptionProductLimits(tx); err != nil {
				t.Fatal(err)
			}
			var p EntitlementProduct
			if err := tx.First(&p).Error; err != nil {
				t.Fatal(err)
			}
			if p.PeriodLimit != before.PeriodLimit {
				t.Fatalf("unexpected repair: %+v", p)
			}
		})
	}
}

func TestYYCPreflightReconcilesMixedVersionLotsWithoutChanges(t *testing.T) {
	db, logDB := prepareYYCLedgerPreflightDBs(t, t.Name())
	lot := UserBalanceLot{Id: "lot", UserID: "u", TotalAmount: 200, UsedAmount: 200, RemainingAmount: 12, Status: UserBalanceLotStatusExhaust}
	if err := db.Create(&lot).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&[]UserBalanceLotTransaction{{Id: "tx1", UserID: "u", LotID: "lot", DeltaAmount: 100, YYCVersion: 1}, {Id: "tx2", UserID: "u", LotID: "lot", DeltaAmount: -200, YYCVersion: 2}}).Error; err != nil {
		t.Fatal(err)
	}
	check := BuildYYCLedgerPreflight(db, logDB, 1000000)
	if check.PreparationReady || check.BalanceLotMismatches != 1 {
		t.Fatalf("expected mismatch: %+v", check)
	}
	if err := db.First(&lot).Error; err != nil || lot.RemainingAmount != 12 {
		t.Fatalf("preflight changed balance: %+v %v", lot, err)
	}
	if err := db.Model(&lot).Update("remaining_amount", 0).Error; err != nil {
		t.Fatal(err)
	}
	if check = BuildYYCLedgerPreflight(db, logDB, 1000000); !check.PreparationReady || check.BalanceLotMismatches != 0 {
		t.Fatalf("expected balanced lot: %+v", check)
	}
}
