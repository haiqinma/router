package model

import (
	"math"
	"net/url"
	"os"
	"testing"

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
	if err := db.AutoMigrate(append(mainYYCVersionedModels, logYYCVersionedModels...)...); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	for _, item := range append(append([]any{}, mainYYCVersionedModels...), logYYCVersionedModels...) {
		if err := db.Migrator().DropColumn(item, "YYCVersion"); err != nil {
			t.Fatalf("drop legacy YYC version column: %v", err)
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
	if newLot.YYCVersion != YYCLedgerVersionLegacy {
		t.Fatalf("new row YYC version=%d, want v1", newLot.YYCVersion)
	}
}

func TestBuildYYCLedgerPreflightReadOnlyAndBlocksUnsafeData(t *testing.T) {
	mainDB := openYYCVersionTestDB(t, t.Name()+"_main")
	logDB := openYYCVersionTestDB(t, t.Name()+"_log")
	if err := mainDB.AutoMigrate(mainYYCVersionedModels...); err != nil {
		t.Fatal(err)
	}
	if err := mainDB.AutoMigrate(&BillingCurrency{}, &Option{}, &SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := logDB.AutoMigrate(logYYCVersionedModels...); err != nil {
		t.Fatal(err)
	}
	if err := logDB.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&[]BillingCurrency{
		{Code: BillingCurrencyCodeUSD, Name: "US Dollar", ChargeRate: 500_000, Status: BillingCurrencyStatusEnabled},
		{Code: BillingCurrencyCodeYYC, Name: "YYC", ChargeRate: 1, Status: BillingCurrencyStatusEnabled},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&Option{Key: "QuotaPerUnit", Value: "500000"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := mainDB.Create(&SchemaMigration{Scope: migrationScopeMain, Version: "202612151000_yyc_ledger_version"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := logDB.Create(&SchemaMigration{Scope: migrationScopeLog, Version: "202612151010_yyc_log_version"}).Error; err != nil {
		t.Fatal(err)
	}
	lot := UserBalanceLot{Id: "lot-1", UserID: "user-1", SourceType: "topup_order", SourceID: "order-1", TotalAmount: 100, RemainingAmount: 100, Status: UserBalanceLotStatusActive}
	if err := mainDB.Create(&lot).Error; err != nil {
		t.Fatal(err)
	}
	ready := BuildYYCLedgerPreflight(mainDB, logDB, 500_000)
	if !ready.PreparationReady || !ready.ReadOnly || ready.CurrentUSDScale != 500_000 || ready.TargetUSDScale != 1_000_000 {
		t.Fatalf("expected clean read-only preparation check, got %+v", ready)
	}
	var persisted UserBalanceLot
	if err := mainDB.First(&persisted, "id = ?", lot.Id).Error; err != nil {
		t.Fatal(err)
	}
	if persisted.TotalAmount != lot.TotalAmount || persisted.YYCVersion != YYCLedgerVersionLegacy {
		t.Fatalf("preflight modified ledger data: %+v", persisted)
	}
	if err := mainDB.Model(&UserBalanceLot{}).Where("id = ?", lot.Id).Update("yyc_version", YYCLedgerVersionNext).Error; err != nil {
		t.Fatal(err)
	}
	mixed := BuildYYCLedgerPreflight(mainDB, logDB, 500_000)
	if mixed.PreparationReady || mixed.Main.RowsWithNoncurrent == 0 {
		t.Fatalf("expected non-current ledger rows to block the preparation check, got %+v", mixed)
	}
	if err := mainDB.Model(&UserBalanceLot{}).Where("id = ?", lot.Id).Update("yyc_version", YYCLedgerVersionLegacy).Error; err != nil {
		t.Fatal(err)
	}

	if err := mainDB.Model(&UserBalanceLot{}).Where("id = ?", lot.Id).Update("total_amount", int64(math.MaxInt64/2+1)).Error; err != nil {
		t.Fatal(err)
	}
	unsafe := BuildYYCLedgerPreflight(mainDB, logDB, 500_000)
	if unsafe.PreparationReady || unsafe.Main.OverflowRiskRows == 0 {
		t.Fatalf("expected overflow to block preparation check, got %+v", unsafe)
	}
	wrongRate := BuildYYCLedgerPreflight(mainDB, logDB, 1_000_000)
	if wrongRate.PreparationReady {
		t.Fatal("expected changed runtime baseline to be blocked before cutover release")
	}
}
