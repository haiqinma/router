package model

import (
	"fmt"
	"net/url"
	"os"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/yeying-community/router/common/random"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openYYCVersionTestDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func prepareYYCLedgerPreflightDBs(t *testing.T, name string) (*gorm.DB, *gorm.DB) {
	t.Helper()
	mainDB := openYYCVersionTestDB(t, name+"_main")
	logDB := openYYCVersionTestDB(t, name+"_log")
	if err := mainDB.AutoMigrate(append(mainYYCVersionedModels, &TopupPlan{}, &EntitlementProduct{}, &Option{}, &BillingCurrency{}, &SchemaMigration{})...); err != nil {
		t.Fatal(err)
	}
	if err := logDB.AutoMigrate(append(logYYCVersionedModels, &SchemaMigration{})...); err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&[]BillingCurrency{
		{Code: BillingCurrencyCodeUSD, Name: "US Dollar", ChargeRate: 1_000_000, Status: BillingCurrencyStatusEnabled},
		{Code: BillingCurrencyCodeYYC, Name: "YYC", ChargeRate: 1, Status: BillingCurrencyStatusEnabled},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&Option{Key: "QuotaPerUnit", Value: "1000000"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, migration := range []SchemaMigration{
		{Scope: migrationScopeMain, Version: yycMainVersionMigration},
		{Scope: migrationScopeMain, Version: "202612151050_yyc_cost_rate_version"},
		{Scope: migrationScopeMain, Version: yycMainCutoverMigration},
	} {
		if err := mainDB.Create(&migration).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, migration := range []SchemaMigration{
		{Scope: migrationScopeLog, Version: yycLogVersionMigration},
		{Scope: migrationScopeLog, Version: yycLogCutoverMigration},
	} {
		if err := logDB.Create(&migration).Error; err != nil {
			t.Fatal(err)
		}
	}
	return mainDB, logDB
}

func TestPostgresYYCLedgerVersionMigration(t *testing.T) {
	raw := os.Getenv("ROUTER_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("set ROUTER_TEST_POSTGRES_URL to run PostgreSQL YYC migration coverage")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("expected a PostgreSQL test URL")
	}
	root, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	rootPool, err := root.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer rootPool.Close()
	schema := "router_test_yyc_" + random.GetUUID()
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer root.Exec("DROP SCHEMA " + schema + " CASCADE")
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.AutoMigrate(append(append(mainYYCVersionedModels, logYYCVersionedModels...), &BillingCurrency{}, &Option{})...); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	for _, item := range append(append([]any{}, mainYYCVersionedModels...), logYYCVersionedModels...) {
		if err := db.Migrator().DropColumn(item, "YYCVersion"); err != nil {
			t.Fatalf("drop legacy YYC version column: %v", err)
		}
		statement := &gorm.Statement{DB: db}
		if err := statement.Parse(item); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("ALTER TABLE \"" + statement.Schema.Table + "\" ADD COLUMN yyc_version SMALLINT NOT NULL DEFAULT 1").Error; err != nil {
			t.Fatalf("add legacy YYC version column: %v", err)
		}
	}
	if err := db.Exec(`
		INSERT INTO user_balance_lots
		(id, user_id, source_type, source_id, total_amount, used_amount, remaining_amount, status)
		VALUES ('pg-lot-1', 'user-1', 'topup_order', 'pg-order-1', 5000000, 1000000, 4000000, 'active')
	`).Error; err != nil {
		t.Fatal(err)
	}
	mainMigration := []versionedMigration{{Version: yycMainVersionMigration, Description: "YYC main marker", Up: migrateYYCLedgerVersionMain}}
	logMigration := []versionedMigration{{Version: yycLogVersionMigration, Description: "YYC log marker", Up: migrateYYCLedgerVersionLog}}
	if err := runVersionedMigrations(db, migrationScopeMain, mainMigration); err != nil {
		t.Fatalf("main migration: %v", err)
	}
	if err := runVersionedMigrations(db, migrationScopeLog, logMigration); err != nil {
		t.Fatalf("log migration: %v", err)
	}
	if err := db.Create(&[]BillingCurrency{
		{Code: BillingCurrencyCodeUSD, Name: "US Dollar", ChargeRate: 1_000_000, Status: BillingCurrencyStatusEnabled},
		{Code: BillingCurrencyCodeYYC, Name: "YYC", ChargeRate: 1, Status: BillingCurrencyStatusEnabled},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Option{Key: "QuotaPerUnit", Value: "1000000"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, migration := range []SchemaMigration{
		{Scope: migrationScopeMain, Version: "202612151050_yyc_cost_rate_version"},
		{Scope: migrationScopeMain, Version: yycMainCutoverMigration},
		{Scope: migrationScopeLog, Version: yycLogCutoverMigration},
	} {
		if err := db.Create(&migration).Error; err != nil {
			t.Fatal(err)
		}
	}
	preflight := BuildYYCLedgerPreflight(db, db, 1_000_000)
	if preflight.Main.InspectionErrors != 0 || preflight.Log.InspectionErrors != 0 {
		t.Fatalf("PostgreSQL YYC preflight queries should complete without inspection errors: %+v", preflight)
	}
	if err := runVersionedMigrations(db, migrationScopeMain, mainMigration); err != nil {
		t.Fatalf("repeat main migration: %v", err)
	}
	var lot UserBalanceLot
	if err := db.First(&lot, "id = ?", "pg-lot-1").Error; err != nil {
		t.Fatal(err)
	}
	if lot.YYCVersion != YYCLedgerVersionLegacy || lot.TotalAmount != 5_000_000 {
		t.Fatalf("PostgreSQL migration altered legacy amount or version: %+v", lot)
	}
}

func TestYYCLedgerVersionMigrationPreservesRowsAndIsIdempotent(t *testing.T) {
	db := openYYCVersionTestDB(t, t.Name())
	if err := db.AutoMigrate(mainYYCVersionedModels...); err != nil {
		t.Fatal(err)
	}
	for _, item := range mainYYCVersionedModels {
		if err := db.Migrator().DropColumn(item, "YYCVersion"); err != nil {
			t.Fatalf("drop legacy version field: %v", err)
		}
		statement := &gorm.Statement{DB: db}
		if err := statement.Parse(item); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("ALTER TABLE `" + statement.Schema.Table + "` ADD COLUMN yyc_version SMALLINT NOT NULL DEFAULT 1").Error; err != nil {
			t.Fatalf("add legacy version field: %v", err)
		}
	}
	if err := db.Exec(`
		INSERT INTO user_balance_lots
		(id, user_id, source_type, source_id, total_amount, used_amount, remaining_amount, status)
		VALUES ('lot-1', 'user-1', 'topup_order', 'order-1', 5000000, 1000000, 4000000, 'active')
	`).Error; err != nil {
		t.Fatal(err)
	}
	migrations := []versionedMigration{{Version: "test_yyc_version", Description: "test YYC version migration", Up: migrateYYCLedgerVersionMain}}
	if err := runVersionedMigrations(db, migrationScopeMain, migrations); err != nil {
		t.Fatalf("first migration: %v", err)
	}
	if err := runVersionedMigrations(db, migrationScopeMain, migrations); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	var lot UserBalanceLot
	if err := db.First(&lot, "id = ?", "lot-1").Error; err != nil {
		t.Fatal(err)
	}
	if lot.YYCVersion != YYCLedgerVersionLegacy || lot.TotalAmount != 5_000_000 || lot.RemainingAmount != 4_000_000 {
		t.Fatalf("legacy balance changed during preparation: %+v", lot)
	}
	newLot := UserBalanceLot{Id: "lot-2", UserID: "user-1", SourceType: "topup_order", SourceID: "order-2", TotalAmount: 100, RemainingAmount: 100, Status: UserBalanceLotStatusActive}
	if err := db.Create(&newLot).Error; err != nil {
		t.Fatal(err)
	}
	if newLot.YYCVersion != YYCLedgerCurrentVersion {
		t.Fatalf("new row YYC version=%d, want current version %d", newLot.YYCVersion, YYCLedgerCurrentVersion)
	}
}

func TestNormalizeLogYYCAmountsPreservesOriginalValuesAndCurrentVersion(t *testing.T) {
	legacy := &Log{
		YYCVersion:                   YYCLedgerVersionLegacy,
		Quota:                        100,
		UserDailyQuota:               20,
		UserEmergencyQuota:           30,
		BillingImageToolChargeAmount: 4,
		BillingChargeAmount:          50,
		EstimatedChargeAmount:        60,
		BillingChargeDeltaAmount:     -10,
	}
	if err := NormalizeLogYYCAmount(legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Quota != 200 || legacy.UserDailyQuota != 40 || legacy.UserEmergencyQuota != 60 ||
		legacy.BillingImageToolChargeAmount != 8 || legacy.BillingChargeAmount != 100 ||
		legacy.EstimatedChargeAmount != 120 || legacy.BillingChargeDeltaAmount != -20 {
		t.Fatalf("legacy log amounts were not normalized: %+v", legacy)
	}
	if legacy.YYCVersion != YYCLedgerVersionLegacy {
		t.Fatalf("log ledger version changed during display normalization: %d", legacy.YYCVersion)
	}

	current := &Log{YYCVersion: YYCLedgerCurrentVersion, Quota: 100, BillingChargeAmount: 50}
	if err := NormalizeLogYYCAmount(current); err != nil {
		t.Fatal(err)
	}
	if current.Quota != 100 || current.BillingChargeAmount != 50 {
		t.Fatalf("current-version log amounts changed: %+v", current)
	}
}

func TestBuildYYCLedgerPreflightReadOnlyAndAllowsVersionedHistory(t *testing.T) {
	mainDB, logDB := prepareYYCLedgerPreflightDBs(t, t.Name())
	lot := UserBalanceLot{Id: "lot-1", UserID: "user-1", SourceType: "topup_order", SourceID: "order-1", TotalAmount: 200, RemainingAmount: 200, Status: UserBalanceLotStatusActive, YYCVersion: YYCLedgerCurrentVersion}
	if err := mainDB.Create(&lot).Error; err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&UserBalanceLotTransaction{
		Id: "tx-1", UserID: "user-1", LotID: lot.Id, SourceType: UserBalanceLotSourceTopup,
		SourceID: "order-1", TxType: UserBalanceLotTxTypeCredit, DeltaAmount: 100,
		YYCVersion: YYCLedgerVersionLegacy,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := logDB.Create(&Log{Id: "legacy-log", UserId: "user-1", Type: LogTypeConsume, Quota: 100, YYCVersion: YYCLedgerVersionLegacy}).Error; err != nil {
		t.Fatal(err)
	}
	ready := BuildYYCLedgerPreflight(mainDB, logDB, 1_000_000)
	if !ready.PreparationReady || !ready.AssetCutoverApplied || !ready.ReadOnly || ready.CurrentUSDScale != 1_000_000 || ready.TargetUSDScale != 1_000_000 {
		t.Fatalf("expected clean read-only current-version check, got %+v", ready)
	}
	var persisted UserBalanceLot
	if err := mainDB.First(&persisted, "id = ?", lot.Id).Error; err != nil {
		t.Fatal(err)
	}
	if persisted.TotalAmount != lot.TotalAmount || persisted.YYCVersion != YYCLedgerCurrentVersion {
		t.Fatalf("preflight modified ledger data: %+v", persisted)
	}
	if ready.Main.RowsWithNoncurrent == 0 || ready.Log.RowsWithNoncurrent == 0 {
		t.Fatalf("expected old transaction and request log versions to remain visible, got %+v", ready)
	}
	if err := mainDB.Model(&UserBalanceLot{}).Where("id = ?", lot.Id).Update("yyc_version", 3).Error; err != nil {
		t.Fatal(err)
	}
	unsupported := BuildYYCLedgerPreflight(mainDB, logDB, 1_000_000)
	if unsupported.PreparationReady || unsupported.Main.RowsWithUnsupported == 0 {
		t.Fatalf("expected an unknown ledger version to block the check, got %+v", unsupported)
	}
}

func TestBuildYYCLedgerPreflightDetectsHistoricalDisplayAndAggregateRisks(t *testing.T) {
	mainDB, logDB := prepareYYCLedgerPreflightDBs(t, t.Name())
	legacyRisk := yycJavaScriptSafeIntegerMax/2 + 1
	if err := mainDB.Create(&TopupOrder{
		Id: "large-historical-order", UserID: "user-large", BusinessType: TopupOrderBusinessBalance,
		Quota: legacyRisk, YYCVersion: YYCLedgerVersionLegacy,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&PublisherSettlementDelivery{
		RequestLogID: "large-delivery", OfferID: "offer-1", PublisherID: "publisher-1", ServiceID: "service-1",
		ConsumerUserID: "user-large", Model: "model-a", Status: PublisherSettlementDeliveryStatusDelivered,
		RefundedQuota: legacyRisk, YYCVersion: YYCLedgerVersionLegacy,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&Redemption{
		Id: "fractional-legacy-redemption", Code: "fractional-code", Status: RedemptionCodeStatusEnabled,
		QuotaAmountSnapshot: decimal.RequireFromString("0.25"), QuotaCurrencySnapshot: BillingCurrencyCodeYYC,
		YYCVersion: YYCLedgerVersionLegacy,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := logDB.Create(&Log{
		Id: "large-historical-log", Type: LogTypeConsume, Quota: legacyRisk,
		BillingImageToolChargeAmount: legacyRisk, BillingChargeDeltaAmount: -legacyRisk,
		YYCVersion: YYCLedgerVersionLegacy,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&UserNotificationEvent{
		ID: "large-retry-notification", EventType: UserNotificationEventTypeTopupFulfilled,
		BusinessID: "large-historical-order", UserID: "user-large", Status: UserNotificationEventStatusFailed,
		Payload: fmt.Sprintf(`{"quota":%d}`, legacyRisk), YYCVersion: YYCLedgerVersionLegacy,
	}).Error; err != nil {
		t.Fatal(err)
	}
	for i, amount := range []int64{4_600_000_000_000_000, 4_600_000_000_000_000} {
		lot := UserBalanceLot{
			Id: fmt.Sprintf("aggregate-lot-%d", i), UserID: "user-aggregate", SourceType: UserBalanceLotSourceTopup,
			SourceID: fmt.Sprintf("aggregate-order-%d", i), RemainingAmount: amount,
			TotalAmount: amount, Status: UserBalanceLotStatusActive, YYCVersion: YYCLedgerVersionNext,
		}
		if err := mainDB.Create(&lot).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := mainDB.Create(&Token{
		Id: "aggregate-token", UserId: "user-token-aggregate", RemainQuota: 4_600_000_000_000_000,
		UsedQuota: 4_600_000_000_000_000, YYCVersion: YYCLedgerVersionNext,
	}).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		subscription := UserPackageSubscription{
			Id: fmt.Sprintf("aggregate-subscription-%d", i), UserID: "user-package-aggregate",
			PackageID: fmt.Sprintf("aggregate-package-%d", i), PackageType: ServicePackageTypeYYCQuota,
			QuotaMetric: ServicePackageQuotaMetricYYC, DailyQuotaLimit: 4_600_000_000_000_000,
			PackageEmergencyQuotaLimit: 4_600_000_000_000_000, StartedAt: 1,
			Status: UserPackageSubscriptionStatusActive, YYCVersion: YYCLedgerVersionNext,
		}
		if err := mainDB.Create(&subscription).Error; err != nil {
			t.Fatal(err)
		}
	}

	preflight := BuildYYCLedgerPreflight(mainDB, logDB, 1_000_000)
	if preflight.PreparationReady {
		t.Fatalf("expected display safety findings to block YYC cutover: %+v", preflight)
	}
	if preflight.Main.DisplayUnsafeAmountRows == 0 || preflight.Log.DisplayUnsafeAmountRows == 0 {
		t.Fatalf("expected main and log historical amount risks, got %+v", preflight)
	}
	if preflight.Main.NonIntegerAmountRows != 1 {
		t.Fatalf("non-integer redemption rows=%d, want 1", preflight.Main.NonIntegerAmountRows)
	}
	if preflight.UnsafeBalanceAggregateUsers != 1 {
		t.Fatalf("unsafe aggregate users=%d, want 1", preflight.UnsafeBalanceAggregateUsers)
	}
	if preflight.UnsafeTokenAggregateRows != 1 {
		t.Fatalf("unsafe token aggregate rows=%d, want 1", preflight.UnsafeTokenAggregateRows)
	}
	if preflight.UnsafePackageAggregateUsers != 1 {
		t.Fatalf("unsafe package aggregate users=%d, want 1", preflight.UnsafePackageAggregateUsers)
	}
	if preflight.RetryNotificationUnsafeRows != 1 {
		t.Fatalf("unsafe retry notification rows=%d, want 1", preflight.RetryNotificationUnsafeRows)
	}
	var order TopupOrder
	if err := mainDB.First(&order, "id = ?", "large-historical-order").Error; err != nil {
		t.Fatal(err)
	}
	if order.Quota != legacyRisk || order.YYCVersion != YYCLedgerVersionLegacy {
		t.Fatalf("read-only preflight modified historical order: %+v", order)
	}
}

func TestYYCPreflightNotificationFailures(t *testing.T) {
	for _, tc := range []struct {
		name, kind, payload string
		errors              int
		overflow, unsafe    int64
	}{
		{"missing quota", UserNotificationEventTypeTopupFulfilled, `{}`, 1, 0, 0},
		{"missing threshold", UserNotificationEventTypeBalanceLow, `{"balance":1}`, 1, 0, 0},
		{"unsafe threshold", UserNotificationEventTypeBalanceLow, `{"balance":0,"threshold":4503599627370496}`, 0, 0, 1},
		{"overflow balance", UserNotificationEventTypeBalanceLow, `{"balance":5000000000000000000,"threshold":9000}`, 0, 1, 0},
		{"invalid amount", UserNotificationEventTypeBalanceLow, `{"balance":0,"threshold":1.2}`, 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, l := prepareYYCLedgerPreflightDBs(t, t.Name())
			if err := m.Create(&UserNotificationEvent{ID: "evt", BusinessID: "test", EventType: tc.kind, YYCVersion: 1, Status: UserNotificationEventStatusFailed, Payload: tc.payload}).Error; err != nil {
				t.Fatal(err)
			}
			check := BuildYYCLedgerPreflight(m, l, 1000000)
			if check.PreparationReady || len(check.Blockers) == 0 || check.Main.InspectionErrors != tc.errors || check.RetryNotificationOverflowRows != tc.overflow || check.RetryNotificationUnsafeRows != tc.unsafe {
				t.Fatalf("unexpected notification check: %+v", check)
			}
		})
	}
}
