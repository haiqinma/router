package model

import (
	"slices"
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

func seedClosedYYCLot(t *testing.T, db *gorm.DB, id, status string) (UserBalanceLot, []UserBalanceLotTransaction) {
	t.Helper()
	lot := UserBalanceLot{
		Id: id, UserID: "owner", SourceType: UserBalanceLotSourceTopup, SourceID: "order-" + id,
		YYCVersion: 2, TotalAmount: 200, UsedAmount: 200, RemainingAmount: 80, Status: status,
		GrantedAt: 10, CreatedAt: 10, UpdatedAt: 30,
	}
	lastType := UserBalanceLotTxTypeConsume
	if status == UserBalanceLotStatusExpired {
		lot.ExpiresAt, lot.ExpiredAt = 29, 30
		lastType = UserBalanceLotTxTypeExpire
	}
	if err := db.Create(&lot).Error; err != nil {
		t.Fatal(err)
	}
	entries := []UserBalanceLotTransaction{
		{Id: id + "-credit", YYCVersion: 1, TxType: UserBalanceLotTxTypeCredit, DeltaAmount: 100, LotRemainingAfter: 100, OccurredAt: 10},
		{Id: id + "-partial", YYCVersion: 2, TxType: UserBalanceLotTxTypeConsume, DeltaAmount: -50, LotRemainingBefore: 200, LotRemainingAfter: 150, OccurredAt: 20},
		{Id: id + "-last", YYCVersion: 2, TxType: lastType, DeltaAmount: -150, LotRemainingBefore: 150, OccurredAt: 30},
	}
	for i := range entries {
		entries[i].LotID, entries[i].UserID = lot.Id, lot.UserID
		entries[i].SourceType, entries[i].SourceID = lot.SourceType, lot.SourceID
	}
	if err := db.Create(&entries).Error; err != nil {
		t.Fatal(err)
	}
	return lot, entries
}

func TestYYCClosedLotRepairPreservesBalancesAndLedger(t *testing.T) {
	db, logDB := prepareYYCLedgerPreflightDBs(t, t.Name())
	expired, expiredTx := seedClosedYYCLot(t, db, "expired", UserBalanceLotStatusExpired)
	exhausted, exhaustedTx := seedClosedYYCLot(t, db, "exhausted", UserBalanceLotStatusExhaust)
	_, _, err := CreditUserBalanceLotWithDB(db, UserBalanceLotCreditInput{
		UserID: "owner", SourceType: UserBalanceLotSourceTopup, SourceID: "current", TotalAmount: 77,
	})
	if err != nil {
		t.Fatal(err)
	}
	checkBalance := func() {
		t.Helper()
		if amount, err := GetEffectiveUserBalanceAmountWithDB(db, "owner", 100); err != nil || amount != 77 {
			t.Fatalf("effective balance=%d, want 77, err=%v", amount, err)
		}
	}
	checkBalance()
	if before := BuildYYCLedgerPreflight(db, logDB, 1_000_000); before.PreparationReady || before.BalanceLotMismatches != 2 {
		t.Fatalf("expected two stale lots: %+v", before)
	}
	if err := repairYYCClosedLotRemaining(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TRIGGER reject_repeated_write BEFORE UPDATE ON user_balance_lots
		BEGIN SELECT RAISE(ABORT, 'unexpected second write'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := repairYYCClosedLotRemaining(db); err != nil {
		t.Fatal(err)
	}
	checkBalance()
	for _, want := range []UserBalanceLot{expired, exhausted} {
		want.RemainingAmount = 0
		var got UserBalanceLot
		if err := db.First(&got, "id = ?", want.Id).Error; err != nil || got != want {
			t.Fatalf("lot=%+v want=%+v err=%v", got, want, err)
		}
	}
	for _, want := range [][]UserBalanceLotTransaction{expiredTx, exhaustedTx} {
		var got []UserBalanceLotTransaction
		if err := db.Where("lot_id = ?", want[0].LotID).Order("occurred_at").Find(&got).Error; err != nil || !slices.Equal(got, want) {
			t.Fatalf("ledger changed: %+v err=%v", got, err)
		}
	}
	if after := BuildYYCLedgerPreflight(db, logDB, 1_000_000); !after.PreparationReady || after.BalanceLotMismatches != 0 {
		t.Fatalf("unexpected preflight after repair: %+v", after)
	}
}

func TestYYCClosedLotRepairSkipsUnverifiedLots(t *testing.T) {
	db, _ := prepareYYCLedgerPreflightDBs(t, t.Name())
	seedClosedYYCLot(t, db, "lot", UserBalanceLotStatusExpired)
	for _, tc := range []struct{ name, change string }{
		{"active past expiry", "UPDATE user_balance_lots SET status = 'active'"},
		{"old version", "UPDATE user_balance_lots SET yyc_version = 1"},
		{"not fully used", "UPDATE user_balance_lots SET used_amount = 199"},
		{"different credit", "UPDATE user_balance_lots SET total_amount = 202, used_amount = 202"},
		{"missing ledger", "DELETE FROM user_balance_lot_transactions"},
		{"invalid version", "UPDATE user_balance_lot_transactions SET yyc_version = 3 WHERE occurred_at = 20"},
		{"different owner", "UPDATE user_balance_lot_transactions SET user_id = 'other' WHERE occurred_at = 20"},
		{"different source", "UPDATE user_balance_lot_transactions SET source_id = 'other' WHERE occurred_at = 20"},
		{"different source type", "UPDATE user_balance_lot_transactions SET source_type = 'redemption' WHERE occurred_at = 20"},
		{"nonzero net", "UPDATE user_balance_lot_transactions SET delta_amount = -55 WHERE occurred_at = 20"},
		{"nonzero last balance", "UPDATE user_balance_lot_transactions SET lot_remaining_after = 1 WHERE occurred_at = 30"},
		{"ambiguous last entry", "UPDATE user_balance_lot_transactions SET occurred_at = 30 WHERE occurred_at = 20"},
		{"wrong closing event", "UPDATE user_balance_lot_transactions SET tx_type = 'consume' WHERE occurred_at = 30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := db.Begin()
			defer tx.Rollback()
			if err := tx.Exec(tc.change).Error; err != nil {
				t.Fatal(err)
			}
			if err := repairYYCClosedLotRemaining(tx); err != nil {
				t.Fatal(err)
			}
			var got UserBalanceLot
			if err := tx.First(&got).Error; err != nil || got.RemainingAmount != 80 {
				t.Fatalf("unverified lot changed: %+v err=%v", got, err)
			}
		})
	}
	if err := db.Where("version = ?", yycMainCutoverMigration).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repairYYCClosedLotRemaining(db); err == nil {
		t.Fatal("expected repair to reject an unconverted ledger")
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
