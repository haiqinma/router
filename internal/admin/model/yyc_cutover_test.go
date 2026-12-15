package model

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/yeying-community/router/common/random"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func openYYCCutoverTestDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	db := openYYCVersionTestDB(t, name)
	if err := db.AutoMigrate(mainYYCVersionedModels...); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&BillingCurrency{}, &Option{}, &SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	for _, migration := range []string{yycMainVersionMigration, "202612151050_yyc_cost_rate_version"} {
		if err := db.Create(&SchemaMigration{Scope: migrationScopeMain, Version: migration}).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func setYYCCutoverSourceBaseline(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Create(&[]BillingCurrency{
		{Code: BillingCurrencyCodeUSD, Name: "US Dollar", ChargeRate: float64(YYCLedgerV1USDScale), Status: BillingCurrencyStatusEnabled},
		{Code: BillingCurrencyCodeCNY, Name: "Chinese Yuan", ChargeRate: float64(YYCLedgerV1USDScale) / 7, Status: BillingCurrencyStatusEnabled},
		{Code: BillingCurrencyCodeYYC, Name: "YYC", ChargeRate: 1, Status: BillingCurrencyStatusEnabled},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Option{Key: "QuotaPerUnit", Value: "500000"}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestPostgresYYCAssetCutoverConvertsAssetsAndKeepsVersionedHistory(t *testing.T) {
	raw := strings.TrimSpace(os.Getenv("ROUTER_TEST_POSTGRES_URL"))
	if raw == "" {
		t.Skip("set ROUTER_TEST_POSTGRES_URL to run PostgreSQL YYC asset cutover coverage")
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
	schema := "router_yyc_cutover_" + random.GetUUID()
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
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

	migrations := mainVersionedMigrations()
	cutover := slices.IndexFunc(migrations, func(m versionedMigration) bool { return m.Version == yycMainCutoverMigration })
	if cutover < 0 {
		t.Fatal("missing YYC asset cutover")
	}
	if err := runVersionedMigrations(db, migrationScopeMain, migrations[:cutover]); err != nil {
		t.Fatalf("run main preparation migrations: %v", err)
	}
	if err := db.Model(&BillingCurrency{}).Where("code = ?", BillingCurrencyCodeUSD).Update("charge_rate", float64(YYCLedgerV1USDScale)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&BillingCurrency{}).Where("code = ?", BillingCurrencyCodeYYC).Update("charge_rate", 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.Assignments(map[string]any{"value": "500000"})}).Create(&Option{Key: "QuotaPerUnit", Value: "500000"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&User{Id: "legacy-user", Username: "legacy-user", Password: "password", UsedQuota: 12, YYCVersion: YYCLedgerVersionV1}).Error; err != nil {
		t.Fatalf("insert legacy user: %v", err)
	}
	if err := db.Create(&UserBalanceLot{Id: "legacy-lot", UserID: "legacy-user", SourceType: UserBalanceLotSourceTopup, SourceID: "legacy-order", TotalAmount: 100, UsedAmount: 20, RemainingAmount: 80, Status: UserBalanceLotStatusActive, YYCVersion: YYCLedgerVersionV1}).Error; err != nil {
		t.Fatalf("insert legacy balance lot: %v", err)
	}
	if err := db.Create(&TopupOrder{Id: "legacy-order", UserID: "legacy-user", GroupID: "original-group", Status: TopupOrderStatusFulfilled, BusinessType: TopupOrderBusinessBalance, Quota: 100, YYCVersion: YYCLedgerVersionV1}).Error; err != nil {
		t.Fatalf("insert historical top-up order: %v", err)
	}
	if err := db.Exec("ALTER TABLE billing_currencies ADD COLUMN yyc_per_unit double precision DEFAULT 500000").Error; err != nil {
		t.Fatal(err)
	}
	seedYYCSubscriptionProduct(t, db, 1, 10_000_000)
	repair := slices.IndexFunc(migrations, func(m versionedMigration) bool {
		return m.Version == "202612151140_yyc_closed_lot_remaining"
	})
	if repair <= cutover {
		t.Fatal("closed lot repair must be registered after the YYC cutover")
	}
	if err := runVersionedMigrations(db, migrationScopeMain, migrations[cutover:repair]); err != nil {
		t.Fatalf("run PostgreSQL asset cutover: %v", err)
	}
	if !t.Run("closed lot repair survives interrupted upgrade and restart", func(t *testing.T) {
		seedClosedYYCLot(t, db, "closed", UserBalanceLotStatusExhaust)
		// Compare persisted rows, including PostgreSQL's fixed-width IDs.
		var lot UserBalanceLot
		if err := db.First(&lot, "id = ?", "closed").Error; err != nil || lot.RemainingAmount != 80 {
			t.Fatalf("invalid starting lot: %+v err=%v", lot, err)
		}
		assertLot := func(want UserBalanceLot) {
			t.Helper()
			var got UserBalanceLot
			if err := db.First(&got, "id = ?", want.Id).Error; err != nil || got != want {
				t.Fatalf("closed lot=%+v want=%+v err=%v", got, want, err)
			}
		}
		interrupted := []versionedMigration{migrations[repair], {
			Version: "test_after_repair",
			Up:      func(*gorm.DB) error { return fmt.Errorf("injected interruption") },
		}}
		if err := runVersionedMigrations(db, migrationScopeMain, interrupted); err == nil || !strings.Contains(err.Error(), "injected interruption") {
			t.Fatalf("expected interruption after repair, got %v", err)
		}
		if hasYYCMigration(db, migrationScopeMain, migrations[repair].Version) {
			t.Fatal("interrupted upgrade retained the repair marker")
		}
		assertLot(lot)
		// Simulate the deployed schema before the ownership columns existed.
		for _, sql := range []string{"ALTER TABLE user_balance_lots DROP COLUMN group_id", "ALTER TABLE redemptions DROP COLUMN archived_at"} {
			if err := db.Exec(sql).Error; err != nil {
				t.Fatal(err)
			}
		}
		// The old process stops before migration. Discard pgx plans prepared
		// against the synthetic fresh schema (its column order differs).
		pool.SetMaxIdleConns(0)
		pool.SetMaxIdleConns(2)
		interrupted = append(slices.Clone(migrations[repair:]), interrupted[1])
		if err := runVersionedMigrations(db, migrationScopeMain, interrupted); err == nil || !strings.Contains(err.Error(), "injected interruption") {
			t.Fatalf("expected interruption after ownership migration, got %v", err)
		}
		if db.Migrator().HasColumn(&UserBalanceLot{}, "GroupID") || db.Migrator().HasColumn(&Redemption{}, "ArchivedAt") {
			t.Fatal("failed upgrade leaked ownership or archive columns")
		}
		lot.RemainingAmount = 0
		for range 2 {
			if err := runMainVersionedMigrations(db); err != nil {
				t.Fatal(err)
			}
			if err := ensureMainVersionedMigrationsCurrent(db); err != nil {
				t.Fatal(err)
			}
			assertLot(lot)
		}
	}) {
		return
	}
	var pinned UserBalanceLot
	if err := db.First(&pinned, "id = ?", "legacy-lot").Error; err != nil || strings.TrimSpace(pinned.GroupID) != "original-group" || pinned.RemainingAmount != 160 {
		t.Fatalf("pinned legacy credit after restart: %+v err=%v", pinned, err)
	}
	if has, err := billingCurrencyColumnExistsWithDB(db, "yyc_per_unit"); err != nil || has {
		t.Fatalf("retired currency column after restart: %t %v", has, err)
	}
	var product EntitlementProduct
	if err := db.First(&product, "id = ?", "sub-package").Error; err != nil {
		t.Fatal(err)
	}
	if product.YYCVersion != 2 || product.PeriodLimit != 20_000_000 || product.QuotaAmount != 20_000_000 {
		t.Fatalf("subscription after migration restart: %+v", product)
	}
	var user User
	if err := db.First(&user, "id = ?", "legacy-user").Error; err != nil {
		t.Fatal(err)
	}
	if user.UsedQuota != 24 || user.YYCVersion != YYCLedgerCurrentVersion {
		t.Fatalf("user after cutover=%+v, want doubled balance and current version", user)
	}
	var lot UserBalanceLot
	if err := db.First(&lot, "id = ?", "legacy-lot").Error; err != nil {
		t.Fatal(err)
	}
	if lot.TotalAmount != 200 || lot.UsedAmount != 40 || lot.RemainingAmount != 160 || lot.YYCVersion != YYCLedgerCurrentVersion {
		t.Fatalf("lot after cutover=%+v, want doubled amounts and current version", lot)
	}
	var order TopupOrder
	if err := db.First(&order, "id = ?", "legacy-order").Error; err != nil {
		t.Fatal(err)
	}
	displayAmount, err := order.DisplayCreditAmount()
	if err != nil {
		t.Fatal(err)
	}
	if order.Quota != 100 || order.YYCVersion != YYCLedgerVersionV1 || displayAmount != 200 {
		t.Fatalf("historical order after cutover=%+v display=%d, want original 100 v1 and current 200", order, displayAmount)
	}
	if err := db.Create(&TopupOrder{
		Id:            "pending-legacy-order",
		UserID:        "user-1",
		TransactionID: "pending-legacy-transaction",
		Status:        TopupOrderStatusPaid,
		BusinessType:  TopupOrderBusinessBalance,
		Quota:         50,
		YYCVersion:    YYCLedgerVersionV1,
	}).Error; err != nil {
		t.Fatalf("insert paid legacy order: %v", err)
	}
	fulfilledOrder, fulfilledNow, err := FulfillTopupOrderWithDB(db, "pending-legacy-order")
	if err != nil {
		t.Fatalf("fulfill legacy order after cutover: %v", err)
	}
	if !fulfilledNow || fulfilledOrder.Quota != 50 || fulfilledOrder.YYCVersion != YYCLedgerVersionV1 {
		t.Fatalf("fulfillment response rewrote the order snapshot: %+v fulfilled_now=%t", fulfilledOrder, fulfilledNow)
	}
	fulfilledDisplayAmount, err := fulfilledOrder.DisplayCreditAmount()
	if err != nil {
		t.Fatal(err)
	}
	if fulfilledDisplayAmount != 100 {
		t.Fatalf("fulfilled order display amount=%d, want 100", fulfilledDisplayAmount)
	}
	var fulfilledLot UserBalanceLot
	if err := db.First(&fulfilledLot, "source_id = ?", "pending-legacy-order").Error; err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(fulfilledLot.GroupID) != "" || fulfilledLot.TotalAmount != 100 || fulfilledLot.YYCVersion != YYCLedgerCurrentVersion {
		t.Fatalf("fulfilled balance lot=%+v, want current-unit amount 100", fulfilledLot)
	}

	if _, created, err := FulfillTopupOrderWithDB(db, "pending-legacy-order"); err != nil || created {
		t.Fatalf("duplicate legacy fulfillment: %v %v", created, err)
	}
	if err := db.AutoMigrate(&Log{}, &BillingSettlement{}); err != nil {
		t.Fatalf("prepare log tables: %v", err)
	}
	logMigrations := []versionedMigration{
		{Version: yycLogVersionMigration, Up: migrateYYCLedgerVersionLog},
		{Version: yycLogCutoverMigration, Up: migrateYYCLedgerCutoverLog},
	}
	if err := runVersionedMigrations(db, migrationScopeLog, logMigrations[:1]); err != nil {
		t.Fatalf("run log version migration: %v", err)
	}
	if err := db.Create(&Log{YYCVersion: YYCLedgerVersionV1, Quota: 10}).Error; err != nil {
		t.Fatalf("insert historical log: %v", err)
	}
	if err := runVersionedMigrations(db, migrationScopeLog, logMigrations[1:]); err != nil {
		t.Fatalf("run log cutover: %v", err)
	}
	var logRow Log
	if err := db.Order("id desc").First(&logRow).Error; err != nil {
		t.Fatal(err)
	}
	if logRow.Quota != 10 || logRow.YYCVersion != YYCLedgerVersionV1 {
		t.Fatalf("historical log changed during cutover: %+v", logRow)
	}
	var defaultValue string
	if err := db.Raw("SELECT column_default FROM information_schema.columns WHERE table_schema = ? AND table_name = ? AND column_name = 'yyc_version'", schema, Log{}.TableName()).Scan(&defaultValue).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(defaultValue, "2") {
		t.Fatalf("new log YYC version default=%q, want current version 2", defaultValue)
	}
	if err := db.AutoMigrate(&ProcurementAttribution{}); err != nil {
		t.Fatal(err)
	}
	createProcurementTestLogs(t, db,
		&Log{Id: "old", Type: LogTypeConsume, CreatedAt: 100, Quota: 100, BillingChargeAmount: 100, YYCVersion: 1},
		&Log{Id: "current", Type: LogTypeConsume, CreatedAt: 101, Quota: 150, BillingChargeAmount: 150, YYCVersion: 2})
	trend, err := ListProcurementTrendWithDB(db, ProcurementTrendQuery{StartAt: 90, EndAt: 110})
	if err != nil || len(trend) != 1 || trend[0].RouterConsumedYYC != 350 {
		t.Fatalf("mixed-version procurement trend: %+v %v", trend, err)
	}
	if err := db.Model(&User{}).Where("id = ?", "legacy-user").Update("email", "notify@example.test").Error; err != nil {
		t.Fatal(err)
	}
	if err := RefreshUserBalanceLowNotificationEventsWithDB(db, 1000, 100); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&UserNotificationEvent{}).Where("user_id = ? AND event_type = ?", "legacy-user", UserNotificationEventTypeBalanceLow).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("expected one low balance notification, got %d, err %v", count, err)
	}
}

func addYYCLegacyVersionToRows(t *testing.T, db *gorm.DB, models ...any) {
	t.Helper()
	for _, item := range models {
		if err := db.Model(item).Where("1 = 1").Update("yyc_version", YYCLedgerVersionV1).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestYYCAssetCutoverConvertsCurrentAssetsAndPreservesHistory(t *testing.T) {
	db := openYYCCutoverTestDB(t, t.Name())
	setYYCCutoverSourceBaseline(t, db)

	threshold := int64(25)
	if err := db.Create(&User{Id: "user-1", Username: "cutover-user", Password: "password", UsedQuota: 10, LowBalanceThreshold: &threshold, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Token{Id: "token-1", Key: "token-key", UserId: "user-1", RemainQuota: 30, UsedQuota: 40, UnlimitedQuota: true, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&PlatformChannel{Id: "channel-1", Name: "cutover-channel", UsedQuota: 50, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserBalanceLot{Id: "lot-1", UserID: "user-1", SourceType: UserBalanceLotSourceTopup, SourceID: "order-1", TotalAmount: 100, UsedAmount: 20, RemainingAmount: 80, Status: UserBalanceLotStatusActive, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserQuotaCounter{UserID: "user-1", CounterType: UserQuotaCounterTypeDaily, PeriodKey: "2026-12-15", ReservedQuota: 3, ConsumedQuota: 4, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&GroupQuotaCounter{GroupID: "group-1", UserID: "user-1", CounterType: GroupQuotaCounterTypeDaily, PeriodKey: "2026-12-15", ReservedQuota: 5, ConsumedQuota: 6, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserPackageUsageCounter{Id: "usage-yyc", SubscriptionID: "sub-1", UserID: "user-1", PackageID: "pkg-1", GroupID: "group-1", Metric: ServicePackageQuotaMetricYYC, LimitAmount: 70, ConsumedAmount: 8, ReservedAmount: 9, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserPackageUsageCounter{Id: "usage-requests", SubscriptionID: "sub-2", UserID: "user-1", PackageID: "pkg-2", GroupID: "group-1", Metric: ServicePackageQuotaMetricRequestCount, LimitAmount: 7, ConsumedAmount: 2, ReservedAmount: 1, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserPackageSubscription{Id: "sub-1", UserID: "user-1", PackageID: "pkg-1", GroupID: "group-1", QuotaMetric: ServicePackageQuotaMetricYYC, PeriodLimit: 10, DailyQuotaLimit: 11, PackageEmergencyQuotaLimit: 12, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserPackageSubscription{Id: "sub-2", UserID: "user-1", PackageID: "pkg-2", GroupID: "group-1", QuotaMetric: ServicePackageQuotaMetricRequestCount, PeriodLimit: 3, DailyQuotaLimit: 4, PackageEmergencyQuotaLimit: 5, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ServicePackage{Id: "pkg-1", Name: "YYC package", QuotaMetric: ServicePackageQuotaMetricYYC, PeriodLimit: 13, DailyQuotaLimit: 14, PackageEmergencyQuotaLimit: 15, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ServicePackage{Id: "pkg-2", Name: "request package", QuotaMetric: ServicePackageQuotaMetricRequestCount, PeriodLimit: 3, DailyQuotaLimit: 4, PackageEmergencyQuotaLimit: 5, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&TopupPlan{Id: "plan-yyc", Name: "YYC plan", GroupID: "group-1", QuotaAmount: 20, QuotaCurrency: BillingCurrencyCodeYYC, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&TopupPlan{Id: "plan-usd", Name: "USD plan", GroupID: "group-1", QuotaAmount: 20, QuotaCurrency: BillingCurrencyCodeUSD, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&EntitlementProduct{Id: "product-yyc", Kind: EntitlementProductKindBalance, Name: "YYC product", GroupID: "group-1", QuotaMetric: ServicePackageQuotaMetricYYC, QuotaAmount: 21, QuotaCurrency: BillingCurrencyCodeYYC, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&EntitlementProduct{Id: "product-requests", Kind: EntitlementProductKindSubscription, Name: "request product", GroupID: "group-1", QuotaMetric: ServicePackageQuotaMetricRequestCount, QuotaAmount: 7, QuotaCurrency: BillingCurrencyCodeYYC, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserBalanceNotificationState{UserID: "user-1", LastBalance: 16, Threshold: 17, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ChannelModelCostRate{Id: "cost-1", ChannelId: "channel-1", Model: "model-1", CapacityUnit: "1m_tokens", UnitCostYyc: 0.25, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&TopupOrder{Id: "historical-order", UserID: "user-1", Status: TopupOrderStatusFulfilled, BusinessType: TopupOrderBusinessBalance, Quota: 100, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&UserBalanceLotTransaction{Id: "historical-transaction", UserID: "user-1", LotID: "lot-1", SourceType: UserBalanceLotSourceTopup, SourceID: "order-1", TxType: UserBalanceLotTxTypeCredit, DeltaAmount: 100, LotRemainingBefore: 0, LotRemainingAfter: 100, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&PublisherSettlementDelivery{RequestLogID: "delivery-1", OfferID: "offer-1", PublisherID: "publisher-1", ServiceID: "service-1", ConsumerUserID: "user-1", Model: "model-1", PlannedQuota: 100, ChargedQuota: 100, Status: PublisherSettlementDeliveryStatusDelivered, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	addYYCLegacyVersionToRows(t, db, &Redemption{}, &RedemptionIssueAuditLog{}, &UserNotificationEvent{})

	if err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{{Version: yycMainCutoverMigration, Description: "test YYC cutover", Up: migrateYYCAssetCutoverMain}}); err != nil {
		t.Fatalf("apply cutover migration: %v", err)
	}

	var user User
	if err := db.First(&user, "id = ?", "user-1").Error; err != nil {
		t.Fatal(err)
	}
	if user.UsedQuota != 20 || user.LowBalanceThreshold == nil || *user.LowBalanceThreshold != 50 || user.YYCVersion != 2 {
		t.Fatalf("user assets not converted: %+v", user)
	}
	var token Token
	if err := db.First(&token, "id = ?", "token-1").Error; err != nil {
		t.Fatal(err)
	}
	if token.RemainQuota != 60 || token.UsedQuota != 80 || token.YYCVersion != 2 {
		t.Fatalf("token amounts not both converted: %+v", token)
	}
	var lot UserBalanceLot
	if err := db.First(&lot, "id = ?", "lot-1").Error; err != nil {
		t.Fatal(err)
	}
	if lot.TotalAmount != 200 || lot.UsedAmount != 40 || lot.RemainingAmount != 160 || lot.YYCVersion != 2 {
		t.Fatalf("balance lot not converted: %+v", lot)
	}
	var usage UserPackageUsageCounter
	if err := db.First(&usage, "id = ?", "usage-yyc").Error; err != nil {
		t.Fatal(err)
	}
	if usage.LimitAmount != 140 || usage.ConsumedAmount != 16 || usage.ReservedAmount != 18 || usage.YYCVersion != 2 {
		t.Fatalf("YYC package usage not converted: %+v", usage)
	}
	usage = UserPackageUsageCounter{}
	if err := db.First(&usage, "id = ?", "usage-requests").Error; err != nil {
		t.Fatal(err)
	}
	if usage.LimitAmount != 7 || usage.ConsumedAmount != 2 || usage.ReservedAmount != 1 || usage.YYCVersion != 2 {
		t.Fatalf("non-YYC usage must retain its native unit: %+v", usage)
	}
	var subscription UserPackageSubscription
	if err := db.First(&subscription, "id = ?", "sub-1").Error; err != nil {
		t.Fatal(err)
	}
	if subscription.PeriodLimit != 20 || subscription.DailyQuotaLimit != 22 || subscription.PackageEmergencyQuotaLimit != 24 || subscription.YYCVersion != 2 {
		t.Fatalf("YYC subscription limits not converted: %+v", subscription)
	}
	subscription = UserPackageSubscription{}
	if err := db.First(&subscription, "id = ?", "sub-2").Error; err != nil {
		t.Fatal(err)
	}
	if subscription.PeriodLimit != 3 || subscription.DailyQuotaLimit != 4 || subscription.PackageEmergencyQuotaLimit != 5 || subscription.YYCVersion != 2 {
		t.Fatalf("non-YYC subscription limits changed: %+v", subscription)
	}
	var plan TopupPlan
	if err := db.First(&plan, "id = ?", "plan-yyc").Error; err != nil {
		t.Fatal(err)
	}
	if plan.QuotaAmount != 40 || plan.YYCVersion != 2 {
		t.Fatalf("YYC top-up plan not converted: %+v", plan)
	}
	plan = TopupPlan{}
	if err := db.First(&plan, "id = ?", "plan-usd").Error; err != nil {
		t.Fatal(err)
	}
	if plan.QuotaAmount != 20 || plan.YYCVersion != 2 {
		t.Fatalf("USD top-up plan changed: %+v", plan)
	}
	var cost ChannelModelCostRate
	if err := db.First(&cost, "id = ?", "cost-1").Error; err != nil {
		t.Fatal(err)
	}
	if cost.UnitCostYyc != 0.5 || cost.YYCVersion != 2 {
		t.Fatalf("procurement quote not converted: %+v", cost)
	}
	var historicalOrder TopupOrder
	if err := db.First(&historicalOrder, "id = ?", "historical-order").Error; err != nil {
		t.Fatal(err)
	}
	if historicalOrder.Quota != 100 || historicalOrder.YYCVersion != 1 {
		t.Fatalf("historical order snapshot was modified: %+v", historicalOrder)
	}
	var historicalTransaction UserBalanceLotTransaction
	if err := db.First(&historicalTransaction, "id = ?", "historical-transaction").Error; err != nil {
		t.Fatal(err)
	}
	if historicalTransaction.DeltaAmount != 100 || historicalTransaction.YYCVersion != 1 {
		t.Fatalf("historical ledger transaction was modified: %+v", historicalTransaction)
	}
	var usdRate, cnyRate BillingCurrency
	if err := db.First(&usdRate, "code = ?", BillingCurrencyCodeUSD).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&cnyRate, "code = ?", BillingCurrencyCodeCNY).Error; err != nil {
		t.Fatal(err)
	}
	if usdRate.ChargeRate != 1_000_000 || math.Abs(cnyRate.ChargeRate-1_000_000.0/7) > 0.000001 {
		t.Fatalf("billing rates not converted: USD=%v CNY=%v", usdRate.ChargeRate, cnyRate.ChargeRate)
	}
	var option Option
	if err := db.First(&option, "key = ?", "QuotaPerUnit").Error; err != nil {
		t.Fatal(err)
	}
	if option.Value != "1000000" {
		t.Fatalf("persisted QuotaPerUnit=%q, want 1000000", option.Value)
	}
	var balanceLot UserBalanceLot
	if err := db.First(&balanceLot, "id = ?", lot.Id).Error; err != nil {
		t.Fatal(err)
	}
	if err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{{Version: yycMainCutoverMigration, Description: "test YYC cutover", Up: migrateYYCAssetCutoverMain}}); err != nil {
		t.Fatalf("repeat cutover migration: %v", err)
	}
	if err := db.First(&balanceLot, "id = ?", lot.Id).Error; err != nil {
		t.Fatal(err)
	}
	if balanceLot.TotalAmount != 200 || balanceLot.YYCVersion != 2 {
		t.Fatalf("repeated migration changed already-current assets: %+v", balanceLot)
	}
}

func TestYYCAssetCutoverBlocksUnresolvedDeliveriesWithoutPartialChanges(t *testing.T) {
	db := openYYCCutoverTestDB(t, t.Name())
	setYYCCutoverSourceBaseline(t, db)
	if err := db.Create(&User{Id: "user-1", Username: "blocked-user", Password: "password", UsedQuota: 10, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&PublisherSettlementDelivery{RequestLogID: "delivery-pending", OfferID: "offer-1", PublisherID: "publisher-1", ServiceID: "service-1", ConsumerUserID: "user-1", Model: "model-1", Status: PublisherSettlementDeliveryStatusPrepared, YYCVersion: 1}).Error; err != nil {
		t.Fatal(err)
	}
	err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{{Version: yycMainCutoverMigration, Description: "test YYC cutover", Up: migrateYYCAssetCutoverMain}})
	if err == nil {
		t.Fatal("expected unresolved publisher settlement to block cutover")
	}
	var user User
	if err := db.First(&user, "id = ?", "user-1").Error; err != nil {
		t.Fatal(err)
	}
	if user.UsedQuota != 10 || user.YYCVersion != 1 {
		t.Fatalf("failed migration partially changed user assets: %+v", user)
	}
	var applied int64
	if err := db.Model(&SchemaMigration{}).Where("scope = ? AND version = ?", migrationScopeMain, yycMainCutoverMigration).Count(&applied).Error; err != nil {
		t.Fatal(err)
	}
	if applied != 0 {
		t.Fatal("failed migration was recorded as applied")
	}
}

func TestYYCAssetCutoverBlocksUnsafeBalanceAggregateWithoutPartialChanges(t *testing.T) {
	db := openYYCCutoverTestDB(t, t.Name())
	setYYCCutoverSourceBaseline(t, db)
	for i := 0; i < 2; i++ {
		lot := UserBalanceLot{
			Id: fmt.Sprintf("unsafe-aggregate-lot-%d", i), UserID: "unsafe-aggregate-user",
			SourceType: UserBalanceLotSourceTopup, SourceID: fmt.Sprintf("unsafe-aggregate-order-%d", i),
			TotalAmount: 2_300_000_000_000_000, RemainingAmount: 2_300_000_000_000_000,
			Status: UserBalanceLotStatusActive, YYCVersion: YYCLedgerVersionV1,
		}
		if err := db.Create(&lot).Error; err != nil {
			t.Fatal(err)
		}
	}
	err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{{Version: yycMainCutoverMigration, Description: "test YYC cutover", Up: migrateYYCAssetCutoverMain}})
	if err == nil || !strings.Contains(err.Error(), "spendable YYC balances outside") {
		t.Fatalf("expected unsafe balance aggregate to block cutover, got %v", err)
	}
	var rows []UserBalanceLot
	if err := db.Order("id asc").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("lot count=%d, want 2", len(rows))
	}
	for i, row := range rows {
		if row.RemainingAmount != 2_300_000_000_000_000 || row.YYCVersion != YYCLedgerVersionV1 {
			t.Fatalf("blocked cutover partially changed lot %d: %+v", i, row)
		}
	}
}

func TestYYCAssetCutoverBlocksFractionalRedemptionSnapshotWithoutPartialChanges(t *testing.T) {
	db := openYYCCutoverTestDB(t, t.Name())
	setYYCCutoverSourceBaseline(t, db)
	redemption := Redemption{
		Id: "fractional-redemption", Code: "fractional-code", Status: RedemptionCodeStatusEnabled,
		QuotaAmountSnapshot: decimal.RequireFromString("0.25"), QuotaCurrencySnapshot: BillingCurrencyCodeYYC,
		YYCVersion: YYCLedgerVersionV1,
	}
	if err := db.Create(&redemption).Error; err != nil {
		t.Fatal(err)
	}
	err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{{Version: yycMainCutoverMigration, Description: "test YYC cutover", Up: migrateYYCAssetCutoverMain}})
	if err == nil || !strings.Contains(err.Error(), "redemption snapshots that are not integer") {
		t.Fatalf("expected fractional redemption snapshot to block cutover, got %v", err)
	}
	var persisted Redemption
	if err := db.First(&persisted, "id = ?", redemption.Id).Error; err != nil {
		t.Fatal(err)
	}
	if persisted.YYCVersion != YYCLedgerVersionV1 || !persisted.QuotaAmountSnapshot.Equal(decimal.RequireFromString("0.25")) {
		t.Fatalf("blocked cutover modified redemption snapshot: %+v", persisted)
	}
}

func TestYYCAssetCutoverBlocksOverflowAndUnexpectedSourceScale(t *testing.T) {
	for _, tc := range []struct {
		name       string
		usedQuota  int64
		usdRate    float64
		wantReason string
	}{
		{name: "overflow", usedQuota: math.MaxInt64/2 + 1, usdRate: 500_000},
		{name: "unexpected source rate", usedQuota: 10, usdRate: 600_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openYYCCutoverTestDB(t, t.Name())
			setYYCCutoverSourceBaseline(t, db)
			if tc.usdRate != 500_000 {
				if err := db.Model(&BillingCurrency{}).Where("code = ?", BillingCurrencyCodeUSD).Update("charge_rate", tc.usdRate).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Create(&User{Id: "user-1", Username: "unsafe-user", Password: "password", UsedQuota: tc.usedQuota, YYCVersion: 1}).Error; err != nil {
				t.Fatal(err)
			}
			err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{{Version: yycMainCutoverMigration, Description: "test YYC cutover", Up: migrateYYCAssetCutoverMain}})
			if err == nil {
				t.Fatal("expected source validation to block cutover")
			}
			var user User
			if err := db.First(&user, "id = ?", "user-1").Error; err != nil {
				t.Fatal(err)
			}
			if user.UsedQuota != tc.usedQuota || user.YYCVersion != 1 {
				t.Fatalf("blocked cutover partially changed assets: %+v", user)
			}
		})
	}
}

func TestYYCAssetCutoverAcceptsFreshInstallAtCurrentBase(t *testing.T) {
	db := openYYCCutoverTestDB(t, t.Name())
	if err := db.Create(&[]BillingCurrency{
		{Code: BillingCurrencyCodeUSD, Name: "US Dollar", ChargeRate: float64(YYCLedgerV2USDScale), Status: BillingCurrencyStatusEnabled},
		{Code: BillingCurrencyCodeYYC, Name: "YYC", ChargeRate: 1, Status: BillingCurrencyStatusEnabled},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Option{Key: "QuotaPerUnit", Value: "1000000"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{{Version: yycMainCutoverMigration, Description: "test YYC cutover", Up: migrateYYCAssetCutoverMain}}); err != nil {
		t.Fatalf("fresh install cutover migration: %v", err)
	}
	if !hasYYCMigration(db, migrationScopeMain, yycMainCutoverMigration) {
		t.Fatal("fresh install cutover migration was not recorded")
	}
}
