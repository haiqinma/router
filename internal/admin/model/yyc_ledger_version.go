package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/helper"
	"gorm.io/gorm"
)

const (
	YYCLedgerVersionLegacy      int16 = 1
	YYCLedgerVersionNext        int16 = 2
	YYCLedgerCurrentVersion           = YYCLedgerVersionNext
	YYCLedgerLegacyUSDScale           = int64(500_000)
	YYCLedgerNextUSDScale             = int64(1_000_000)
	yycJavaScriptSafeIntegerMax       = int64(1<<53 - 1)
	yycMainVersionMigration           = "202612151000_yyc_ledger_version"
	yycLogVersionMigration            = "202612151010_yyc_log_version"
	yycMainCutoverMigration           = "202612151100_yyc_asset_cutover"
	yycLogCutoverMigration            = "202612151110_yyc_log_cutover"
)

var mainYYCVersionedModels = []any{
	&User{}, &Token{}, &PlatformChannel{}, &UserBalanceLot{},
	&UserBalanceLotTransaction{}, &TopupOrder{}, &TopupPlan{},
	&EntitlementProduct{}, &ServicePackage{}, &UserPackageSubscription{},
	&UserPackageUsageCounter{}, &UserQuotaCounter{}, &GroupQuotaCounter{},
	&Redemption{}, &RedemptionIssueAuditLog{}, &UserNotificationEvent{},
	&UserBalanceNotificationState{}, &PublisherSettlementDelivery{},
	&ChannelModelCostRate{},
}

var mainYYCAmountColumns = map[string][]string{
	"users":                            {"used_quota", "low_balance_threshold"},
	"api_tokens":                       {"remain_quota", "used_quota"},
	"platform_channels":                {"used_quota"},
	"user_balance_lots":                {"total_amount", "used_amount", "remaining_amount"},
	"user_balance_lot_transactions":    {"delta_amount", "lot_remaining_before", "lot_remaining_after"},
	"topup_orders":                     {"quota"},
	"user_quota_counters":              {"reserved_quota", "consumed_quota"},
	"group_quota_counters":             {"reserved_quota", "consumed_quota"},
	"user_package_usage_counters":      {"limit_amount", "consumed_amount", "reserved_amount"},
	"user_package_subscriptions":       {"period_limit", "daily_quota_limit", "package_emergency_quota_limit"},
	"service_packages":                 {"period_limit", "daily_quota_limit", "package_emergency_quota_limit"},
	"user_balance_notification_states": {"last_balance", "threshold"},
	"entitlement_products":             {"period_limit"},
	"publisher_settlement_deliveries":  {"planned_quota", "charged_quota", "refunded_quota"},
}

var mainYYCAmountFilters = map[string]string{
	"user_package_usage_counters": "metric = 'yyc'",
	"user_package_subscriptions":  "quota_metric = 'yyc'",
	"service_packages":            "quota_metric = 'yyc'",
	"entitlement_products":        "kind = 'subscription' AND quota_metric = 'yyc' AND UPPER(quota_currency) = 'YYC'",
}

var logYYCVersionedModels = []any{&Log{}, &BillingSettlement{}}

var logYYCAmountColumns = map[string][]string{
	"event_logs":          {"quota", "billing_image_tool_charge_amount", "estimated_charge_amount", "billing_charge_delta_amount", "user_daily_quota", "user_emergency_quota"},
	"billing_settlements": {"charge_amount", "estimated_charge_amount", "charge_delta_amount"},
}

func migrateYYCLedgerVersionMain(tx *gorm.DB) error {
	return addYYCVersionColumns(tx, mainYYCVersionedModels)
}

func migrateYYCLedgerVersionLog(tx *gorm.DB) error {
	return addYYCVersionColumns(tx, logYYCVersionedModels)
}

func migrateYYCCostRateVersion(tx *gorm.DB) error {
	if tx == nil || !tx.Migrator().HasTable(&ChannelModelCostRate{}) {
		return fmt.Errorf("channel model cost rate table is missing")
	}
	if tx.Migrator().HasColumn(&ChannelModelCostRate{}, "YYCVersion") {
		return nil
	}
	return tx.Exec("ALTER TABLE channel_model_cost_rates ADD COLUMN yyc_version SMALLINT NOT NULL DEFAULT 1").Error
}

func ConvertYYCAmount(amount int64, fromVersion, toVersion int16) (int64, error) {
	fromScale, err := YYCScaleForVersion(fromVersion)
	if err != nil {
		return 0, err
	}
	toScale, err := YYCScaleForVersion(toVersion)
	if err != nil {
		return 0, err
	}
	if fromScale == toScale {
		return amount, nil
	}
	if fromScale == YYCLedgerLegacyUSDScale && toScale == YYCLedgerNextUSDScale {
		if amount > math.MaxInt64/2 || amount < math.MinInt64/2 {
			return 0, fmt.Errorf("YYC amount overflows converting from version %d to %d", fromVersion, toVersion)
		}
		return amount * 2, nil
	}
	if fromScale == YYCLedgerNextUSDScale && toScale == YYCLedgerLegacyUSDScale {
		if amount%2 != 0 {
			return 0, fmt.Errorf("YYC amount cannot be represented exactly in version %d", toVersion)
		}
		return amount / 2, nil
	}
	return 0, fmt.Errorf("unsupported YYC conversion from version %d to %d", fromVersion, toVersion)
}

func YYCScaleForVersion(version int16) (int64, error) {
	switch version {
	case YYCLedgerVersionLegacy:
		return YYCLedgerLegacyUSDScale, nil
	case YYCLedgerVersionNext:
		return YYCLedgerNextUSDScale, nil
	default:
		return 0, fmt.Errorf("unsupported YYC ledger version %d", version)
	}
}

func ConvertYYCDecimalAmount(amount decimal.Decimal, fromVersion, toVersion int16) (decimal.Decimal, error) {
	fromScale, err := YYCScaleForVersion(fromVersion)
	if err != nil {
		return decimal.Zero, err
	}
	toScale, err := YYCScaleForVersion(toVersion)
	if err != nil {
		return decimal.Zero, err
	}
	return amount.Mul(decimal.NewFromInt(toScale)).Div(decimal.NewFromInt(fromScale)), nil
}

func NormalizeYYCAmount(amount int64, version int16) (int64, error) {
	return ConvertYYCAmount(amount, version, YYCLedgerCurrentVersion)
}

// Callers supply only static SQL expressions, never request parameters.
func YYCAmountSQL(column string) string {
	return yycAmountSQL(column, "yyc_version")
}

func yycAmountSQL(amount, version string) string {
	return fmt.Sprintf("CASE WHEN %s = %d THEN (%s) * %d ELSE %s END", version, YYCLedgerVersionLegacy, amount, YYCLedgerNextUSDScale/YYCLedgerLegacyUSDScale, amount)
}

func NormalizeLogYYCAmount(row *Log) error {
	if row == nil {
		return nil
	}
	convertInt64 := func(value *int64) error {
		converted, err := NormalizeYYCAmount(*value, row.YYCVersion)
		if err != nil {
			return err
		}
		if converted != *value {
			*value = converted
		}
		return nil
	}
	if err := convertInt64(&row.Quota); err != nil {
		return err
	}
	if err := convertInt64(&row.BillingImageToolChargeAmount); err != nil {
		return err
	}
	if err := convertInt64(&row.BillingChargeAmount); err != nil {
		return err
	}
	if err := convertInt64(&row.EstimatedChargeAmount); err != nil {
		return err
	}
	if err := convertInt64(&row.BillingChargeDeltaAmount); err != nil {
		return err
	}
	convertInt := func(value *int) error {
		converted, err := NormalizeYYCAmount(int64(*value), row.YYCVersion)
		if err != nil {
			return err
		}
		if int64(int(converted)) != converted {
			return fmt.Errorf("YYC amount overflows platform int")
		}
		if int(converted) != *value {
			*value = int(converted)
		}
		return nil
	}
	if err := convertInt(&row.UserDailyQuota); err != nil {
		return err
	}
	if err := convertInt(&row.UserEmergencyQuota); err != nil {
		return err
	}
	return nil
}

func NormalizeLogsYYCAmounts(rows []*Log) error {
	for _, row := range rows {
		if err := NormalizeLogYYCAmount(row); err != nil {
			return err
		}
	}
	return nil
}

func NormalizeUserBalanceLotTransactionYYCAmounts(row *UserBalanceLotTransaction) error {
	if row == nil {
		return nil
	}
	for _, value := range []*int64{&row.DeltaAmount, &row.LotRemainingBefore, &row.LotRemainingAfter} {
		converted, err := NormalizeYYCAmount(*value, row.YYCVersion)
		if err != nil {
			return err
		}
		*value = converted
	}
	return nil
}

func addYYCVersionColumns(tx *gorm.DB, models []any) error {
	if tx == nil {
		return fmt.Errorf("database handle is nil")
	}
	for _, item := range models {
		if !tx.Migrator().HasTable(item) {
			return fmt.Errorf("required YYC ledger table is missing")
		}
		if tx.Migrator().HasColumn(item, "YYCVersion") {
			continue
		}
		if err := tx.Migrator().AddColumn(item, "YYCVersion"); err != nil {
			return fmt.Errorf("add yyc_version to %T: %w", item, err)
		}
	}
	return nil
}

type YYCLedgerVersionCheck struct {
	Database                string `json:"database"`
	MigrationApplied        bool   `json:"migration_applied"`
	VersionedTables         int    `json:"versioned_tables"`
	MissingTables           int    `json:"missing_tables"`
	RowsChecked             int64  `json:"rows_checked"`
	RowsWithNoncurrent      int64  `json:"rows_with_legacy_version"`
	RowsWithUnsupported     int64  `json:"rows_with_unsupported_version"`
	OverflowRiskRows        int64  `json:"overflow_risk_rows"`
	DisplayUnsafeAmountRows int64  `json:"display_unsafe_amount_rows"`
	NonIntegerAmountRows    int64  `json:"non_integer_normalized_amount_rows"`
	InspectionErrors        int    `json:"inspection_errors"`
}

type YYCLedgerPreflight struct {
	PreparationReady              bool                  `json:"preparation_ready"`
	AssetCutoverApplied           bool                  `json:"asset_cutover_applied"`
	ReadOnly                      bool                  `json:"read_only"`
	CurrentVersion                int16                 `json:"current_version"`
	CurrentUSDScale               int64                 `json:"current_yyc_per_usd"`
	TargetUSDScale                int64                 `json:"target_yyc_per_usd"`
	AssetRowsWithNoncurrent       int64                 `json:"asset_rows_with_noncurrent_version"`
	UnsafeBalanceAggregateUsers   int64                 `json:"unsafe_balance_aggregate_users"`
	UnsafeTokenAggregateRows      int64                 `json:"unsafe_token_aggregate_rows"`
	UnsafePackageAggregateUsers   int64                 `json:"unsafe_package_aggregate_users"`
	SubscriptionProductMismatches int64                 `json:"subscription_product_mismatches"`
	BalanceLotMismatches          int64                 `json:"balance_lot_mismatches"`
	RetryNotificationOverflowRows int64                 `json:"retry_notification_overflow_rows"`
	RetryNotificationUnsafeRows   int64                 `json:"retry_notification_unsafe_rows"`
	Main                          YYCLedgerVersionCheck `json:"main"`
	Log                           YYCLedgerVersionCheck `json:"log"`
	Blockers                      []string              `json:"blockers"`
}

func BuildYYCLedgerPreflight(mainDB, logDB *gorm.DB, runtimeUSDScale float64) YYCLedgerPreflight {
	result := YYCLedgerPreflight{
		ReadOnly: true, CurrentVersion: YYCLedgerCurrentVersion,
		CurrentUSDScale: YYCLedgerNextUSDScale, TargetUSDScale: YYCLedgerNextUSDScale,
		Blockers: []string{},
	}
	if mainDB == nil {
		result.Blockers = append(result.Blockers, "主数据库不可用")
		return result
	}
	if logDB == nil {
		result.Blockers = append(result.Blockers, "日志数据库不可用")
		return result
	}
	result.AssetCutoverApplied = hasYYCMigration(mainDB, migrationScopeMain, yycMainCutoverMigration) && hasYYCMigration(logDB, migrationScopeLog, yycLogCutoverMigration)
	result.Main = inspectYYCLedgerDatabase(mainDB, "main", mainYYCVersionedModels, mainYYCAmountColumns, migrationScopeMain, yycMainVersionMigration)
	result.Log = inspectYYCLedgerDatabase(logDB, "log", logYYCVersionedModels, logYYCAmountColumns, migrationScopeLog, yycLogVersionMigration)
	if !result.AssetCutoverApplied {
		result.Blockers = append(result.Blockers, "YYC 资产切换迁移未完成")
	}
	if !result.Main.MigrationApplied {
		result.Blockers = append(result.Blockers, "主库 YYC 版本迁移未完成")
	}
	if !result.Log.MigrationApplied {
		result.Blockers = append(result.Blockers, "日志库 YYC 版本迁移未完成")
	}
	var assetVersionErr error
	result.AssetRowsWithNoncurrent, assetVersionErr = countYYCAssetRowsWithNoncurrentVersion(mainDB)
	if assetVersionErr != nil {
		result.Main.InspectionErrors++
	}
	if result.AssetRowsWithNoncurrent > 0 {
		result.Blockers = append(result.Blockers, "存在未迁移到当前版本的账户、权益或额度数据")
	}
	if result.Main.MissingTables > 0 || result.Log.MissingTables > 0 {
		result.Blockers = append(result.Blockers, "存在缺少 YYC 版本字段的账务表")
	}
	if result.Main.RowsWithUnsupported > 0 || result.Log.RowsWithUnsupported > 0 {
		result.Blockers = append(result.Blockers, "账务记录包含无法识别的 YYC 版本")
	}
	if result.Main.OverflowRiskRows > 0 || result.Log.OverflowRiskRows > 0 {
		result.Blockers = append(result.Blockers, "存在翻倍后可能溢出的金额")
	}
	result.UnsafeBalanceAggregateUsers, assetVersionErr = countYYCUnsafeAvailableBalanceAggregates(mainDB)
	if assetVersionErr != nil {
		result.Main.InspectionErrors++
	}
	result.UnsafeTokenAggregateRows, assetVersionErr = countYYCUnsafeTokenAggregates(mainDB)
	if assetVersionErr != nil {
		result.Main.InspectionErrors++
	}
	result.UnsafePackageAggregateUsers, assetVersionErr = countYYCUnsafePackageQuotaAggregates(mainDB)
	if assetVersionErr != nil {
		result.Main.InspectionErrors++
	}
	result.RetryNotificationOverflowRows, result.RetryNotificationUnsafeRows, assetVersionErr = inspectRetryableYYCNotificationPayloads(mainDB)
	if assetVersionErr != nil {
		result.Main.InspectionErrors++
	}
	result.SubscriptionProductMismatches, assetVersionErr = countYYCSubscriptionProductMismatches(mainDB)
	if assetVersionErr != nil {
		result.Main.InspectionErrors++
	} else if result.SubscriptionProductMismatches > 0 {
		result.Blockers = append(result.Blockers, "YYC 订阅商品与服务套餐不一致")
	}
	result.BalanceLotMismatches, assetVersionErr = countYYCBalanceLotMismatches(mainDB)
	if assetVersionErr != nil {
		result.Main.InspectionErrors++
	} else if result.BalanceLotMismatches > 0 {
		result.Blockers = append(result.Blockers, "余额批次与流水净额不一致")
	}
	if result.Main.InspectionErrors > 0 || result.Log.InspectionErrors > 0 {
		result.Blockers = append(result.Blockers, "部分账务表无法完成只读检查")
	}
	if result.Main.DisplayUnsafeAmountRows > 0 || result.Log.DisplayUnsafeAmountRows > 0 || result.UnsafeBalanceAggregateUsers > 0 || result.UnsafeTokenAggregateRows > 0 || result.UnsafePackageAggregateUsers > 0 || result.RetryNotificationUnsafeRows > 0 {
		result.Blockers = append(result.Blockers, "存在超出 JavaScript 安全整数范围的 YYC 金额或余额合计")
	}
	if result.Main.NonIntegerAmountRows > 0 || result.Log.NonIntegerAmountRows > 0 {
		result.Blockers = append(result.Blockers, "兑换码 YYC 快照归一后不是整数，无法按当前余额账本履约")
	}
	if result.RetryNotificationOverflowRows > 0 {
		result.Blockers = append(result.Blockers, "待重试通知载荷中的 YYC 金额换算会溢出")
	}
	if !expectedYYCScale(runtimeUSDScale, float64(YYCLedgerNextUSDScale)) {
		result.Blockers = append(result.Blockers, "运行配置 USD 折算率与当前 YYC 基准不一致")
	}
	if err := checkYYCBillingRates(mainDB, runtimeUSDScale, YYCLedgerNextUSDScale, &result.Blockers); err != nil {
		result.Blockers = append(result.Blockers, "读取持久化计费基准失败")
	}
	result.PreparationReady = len(result.Blockers) == 0
	return result
}

func inspectYYCLedgerDatabase(db *gorm.DB, name string, models []any, amountColumns map[string][]string, scope, migrationVersion string) YYCLedgerVersionCheck {
	check := YYCLedgerVersionCheck{Database: name, MigrationApplied: hasYYCMigration(db, scope, migrationVersion)}
	for _, item := range models {
		if !db.Migrator().HasTable(item) {
			check.MissingTables++
			continue
		}
		if !db.Migrator().HasColumn(item, "YYCVersion") {
			check.MissingTables++
			continue
		}
		check.VersionedTables++
		var count int64
		if err := db.Model(item).Count(&count).Error; err != nil {
			check.InspectionErrors++
		} else {
			check.RowsChecked += count
		}
		var unsupported int64
		if err := db.Model(item).Where("yyc_version <> ?", YYCLedgerCurrentVersion).Count(&unsupported).Error; err != nil {
			check.InspectionErrors++
		} else {
			check.RowsWithNoncurrent += unsupported
		}
		if err := db.Model(item).Where("yyc_version < ? OR yyc_version > ?", YYCLedgerVersionLegacy, YYCLedgerVersionNext).Count(&unsupported).Error; err != nil {
			check.InspectionErrors++
		} else {
			check.RowsWithUnsupported += unsupported
		}
	}
	for table, columns := range amountColumns {
		if !db.Migrator().HasTable(table) {
			continue
		}
		if !db.Migrator().HasColumn(table, "yyc_version") {
			check.InspectionErrors++
			continue
		}
		overflowConditions := make([]string, 0, len(columns))
		unsafeConditions := make([]string, 0, len(columns)*2)
		overflowArgs := make([]any, 0, len(columns)*2)
		unsafeArgs := make([]any, 0, len(columns)*4)
		for _, column := range columns {
			if !db.Migrator().HasColumn(table, column) {
				check.InspectionErrors++
				continue
			}
			overflowConditions = append(overflowConditions, fmt.Sprintf("(yyc_version = %d AND (%s > ? OR %s < ?))", YYCLedgerVersionLegacy, column, column))
			overflowArgs = append(overflowArgs, int64(math.MaxInt64/2), int64(math.MinInt64/2))
			unsafeConditions = append(unsafeConditions,
				fmt.Sprintf("(yyc_version = %d AND (%s > ? OR %s < ?))", YYCLedgerVersionLegacy, column, column),
				fmt.Sprintf("(yyc_version = %d AND (%s > ? OR %s < ?))", YYCLedgerVersionNext, column, column),
			)
			unsafeArgs = append(unsafeArgs, yycJavaScriptSafeIntegerMax/2, -yycJavaScriptSafeIntegerMax/2,
				yycJavaScriptSafeIntegerMax, -yycJavaScriptSafeIntegerMax)
		}
		if len(overflowConditions) == 0 {
			continue
		}
		where := mainYYCAmountFilters[table]
		count, err := countYYCAffectedRows(db, table, overflowConditions, overflowArgs, where)
		if err != nil {
			check.InspectionErrors++
		} else {
			check.OverflowRiskRows += count
		}
		count, err = countYYCAffectedRows(db, table, unsafeConditions, unsafeArgs, where)
		if err != nil {
			check.InspectionErrors++
		} else {
			check.DisplayUnsafeAmountRows += count
		}
	}
	if scope != migrationScopeMain {
		return check
	}
	check.OverflowRiskRows += inspectDecimalYYCAmountRows(db, map[string]yycDecimalAmountSpec{
		"topup_plans":          {Columns: []string{"quota_amount"}, CurrencyColumn: "quota_currency", RequireYYCMetric: false, ProductNumericPrecision: true},
		"entitlement_products": {Columns: []string{"quota_amount"}, CurrencyColumn: "quota_currency", MetricColumn: "quota_metric", RequireYYCMetric: true, ProductNumericPrecision: true},
	}, &check.InspectionErrors)
	check.DisplayUnsafeAmountRows += inspectDecimalYYCAmountRows(db, map[string]yycDecimalAmountSpec{
		"topup_plans":                 {Columns: []string{"quota_amount"}, CurrencyColumn: "quota_currency"},
		"entitlement_products":        {Columns: []string{"quota_amount"}, CurrencyColumn: "quota_currency", MetricColumn: "quota_metric", RequireYYCMetric: true},
		"redemptions":                 {Columns: []string{"quota_amount_snapshot"}, CurrencyColumn: "quota_currency_snapshot"},
		"redemption_issue_audit_logs": {Columns: []string{"quota_amount_snapshot"}, CurrencyColumn: "quota_currency_snapshot"},
	}, &check.InspectionErrors)
	check.OverflowRiskRows += inspectDecimalYYCAmountRows(db, map[string]yycDecimalAmountSpec{
		"redemptions":                 {Columns: []string{"quota_amount_snapshot"}, CurrencyColumn: "quota_currency_snapshot", MaxLegacyMagnitude: "4611686018427387903"},
		"redemption_issue_audit_logs": {Columns: []string{"quota_amount_snapshot"}, CurrencyColumn: "quota_currency_snapshot", MaxLegacyMagnitude: "4611686018427387903"},
	}, &check.InspectionErrors)
	check.NonIntegerAmountRows += inspectNonIntegerRedemptionYYCSnapshots(db, "redemptions", &check.InspectionErrors)
	check.NonIntegerAmountRows += inspectNonIntegerRedemptionYYCSnapshots(db, "redemption_issue_audit_logs", &check.InspectionErrors)
	return check
}

func inspectNonIntegerRedemptionYYCSnapshots(db *gorm.DB, table string, inspectionErrors *int) int64 {
	if !db.Migrator().HasTable(table) {
		return 0
	}
	for _, column := range []string{"yyc_version", "quota_currency_snapshot", "quota_amount_snapshot"} {
		if !db.Migrator().HasColumn(table, column) {
			*inspectionErrors++
			return 0
		}
	}
	var count int64
	query := fmt.Sprintf(`UPPER(quota_currency_snapshot) = ? AND (
		(yyc_version = %d AND quota_amount_snapshot * 2 <> ROUND(quota_amount_snapshot * 2, 0)) OR
		(yyc_version = %d AND quota_amount_snapshot <> ROUND(quota_amount_snapshot, 0))
	)`, YYCLedgerVersionLegacy, YYCLedgerVersionNext)
	if err := db.Table(table).Where(query, BillingCurrencyCodeYYC).Count(&count).Error; err != nil {
		*inspectionErrors++
		return 0
	}
	return count
}

func countYYCAffectedRows(db *gorm.DB, table string, conditions []string, args []any, extraWhere string) (int64, error) {
	if len(conditions) == 0 {
		return 0, nil
	}
	query := "(" + strings.Join(conditions, ") OR (") + ")"
	if strings.TrimSpace(extraWhere) != "" {
		query = "(" + extraWhere + ") AND (" + query + ")"
	}
	var count int64
	if err := db.Table(table).Where(query, args...).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

type yycDecimalAmountSpec struct {
	Columns                 []string
	CurrencyColumn          string
	MetricColumn            string
	RequireYYCMetric        bool
	ProductNumericPrecision bool
	MaxLegacyMagnitude      string
}

func inspectDecimalYYCAmountRows(db *gorm.DB, specs map[string]yycDecimalAmountSpec, inspectionErrors *int) int64 {
	var matches int64
	for table, spec := range specs {
		if !db.Migrator().HasTable(table) {
			continue
		}
		if !db.Migrator().HasColumn(table, "yyc_version") || !db.Migrator().HasColumn(table, spec.CurrencyColumn) {
			*inspectionErrors++
			continue
		}
		conditions := make([]string, 0, len(spec.Columns))
		args := make([]any, 0, len(spec.Columns)*4)
		for _, column := range spec.Columns {
			if !db.Migrator().HasColumn(table, column) {
				*inspectionErrors++
				continue
			}
			legacyLimit := "4503599627370495"
			currentLimit := "9007199254740991"
			if spec.MaxLegacyMagnitude != "" {
				legacyLimit = spec.MaxLegacyMagnitude
				currentLimit = "9223372036854775807"
			}
			conditions = append(conditions,
				fmt.Sprintf("(yyc_version = %d AND (%s > ? OR %s < ?))", YYCLedgerVersionLegacy, column, column),
				fmt.Sprintf("(yyc_version = %d AND (%s > ? OR %s < ?))", YYCLedgerVersionNext, column, column),
			)
			args = append(args, legacyLimit, "-"+legacyLimit, currentLimit, "-"+currentLimit)
			if spec.ProductNumericPrecision {
				conditions = append(conditions, fmt.Sprintf("(yyc_version = %d AND (%s > ? OR %s < ?))", YYCLedgerVersionLegacy, column, column))
				args = append(args, "499999999999.999999", "-499999999999.999999")
			}
		}
		if len(conditions) == 0 {
			continue
		}
		where := fmt.Sprintf("UPPER(%s) = ?", spec.CurrencyColumn)
		args = append([]any{BillingCurrencyCodeYYC}, args...)
		if spec.RequireYYCMetric {
			if !db.Migrator().HasColumn(table, spec.MetricColumn) {
				*inspectionErrors++
				continue
			}
			where += fmt.Sprintf(" AND %s = 'yyc'", spec.MetricColumn)
		}
		count, err := countYYCAffectedRows(db, table, conditions, args, where)
		if err != nil {
			*inspectionErrors++
		} else {
			matches += count
		}
	}
	return matches
}

func countYYCUnsafeAvailableBalanceAggregates(db *gorm.DB) (int64, error) {
	if db == nil || !db.Migrator().HasTable(&UserBalanceLot{}) || !db.Migrator().HasColumn(&UserBalanceLot{}, "YYCVersion") {
		return 0, fmt.Errorf("balance lot table or YYC version field is missing")
	}
	rows, err := db.Model(&UserBalanceLot{}).
		Select("user_id, remaining_amount, yyc_version").
		Where("status = ? AND remaining_amount > 0 AND (expires_at = 0 OR expires_at > ?)", UserBalanceLotStatusActive, helper.GetTimestamp()).
		Order("user_id ASC").Rows()
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var currentUser string
	hasCurrentUser := false
	var total big.Int
	var unsafeUsers int64
	limit := big.NewInt(yycJavaScriptSafeIntegerMax)
	negativeLimit := big.NewInt(-yycJavaScriptSafeIntegerMax)
	for rows.Next() {
		var userID string
		var amount int64
		var version int16
		if err := rows.Scan(&userID, &amount, &version); err != nil {
			return unsafeUsers, err
		}
		if hasCurrentUser && userID != currentUser {
			if total.Cmp(limit) > 0 || total.Cmp(negativeLimit) < 0 {
				unsafeUsers++
			}
			total.SetInt64(0)
		}
		currentUser = userID
		hasCurrentUser = true
		converted, err := NormalizeYYCAmount(amount, version)
		if err != nil {
			return unsafeUsers, fmt.Errorf("normalize balance lot for user %s: %w", userID, err)
		}
		total.Add(&total, big.NewInt(converted))
	}
	if err := rows.Err(); err != nil {
		return unsafeUsers, err
	}
	if hasCurrentUser && (total.Cmp(limit) > 0 || total.Cmp(negativeLimit) < 0) {
		unsafeUsers++
	}
	return unsafeUsers, nil
}

func countYYCUnsafeTokenAggregates(db *gorm.DB) (int64, error) {
	if db == nil || !db.Migrator().HasTable(&Token{}) || !db.Migrator().HasColumn(&Token{}, "YYCVersion") {
		return 0, fmt.Errorf("token table or YYC version field is missing")
	}
	rows, err := db.Model(&Token{}).
		Select("remain_quota, used_quota, yyc_version, unlimited_quota").
		Where("unlimited_quota = ?", false).Rows()
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	limit := big.NewInt(yycJavaScriptSafeIntegerMax)
	negativeLimit := big.NewInt(-yycJavaScriptSafeIntegerMax)
	var unsafeRows int64
	for rows.Next() {
		var remaining, used int64
		var version int16
		var unlimited bool
		if err := rows.Scan(&remaining, &used, &version, &unlimited); err != nil {
			return unsafeRows, err
		}
		if unlimited {
			continue
		}
		normalizedRemaining, err := NormalizeYYCAmount(remaining, version)
		if err != nil {
			return unsafeRows, err
		}
		normalizedUsed, err := NormalizeYYCAmount(used, version)
		if err != nil {
			return unsafeRows, err
		}
		total := new(big.Int).Add(big.NewInt(normalizedRemaining), big.NewInt(normalizedUsed))
		if total.Cmp(limit) > 0 || total.Cmp(negativeLimit) < 0 {
			unsafeRows++
		}
	}
	if err := rows.Err(); err != nil {
		return unsafeRows, err
	}
	return unsafeRows, nil
}

func countYYCUnsafePackageQuotaAggregates(db *gorm.DB) (int64, error) {
	if db == nil || !db.Migrator().HasTable(&UserPackageSubscription{}) || !db.Migrator().HasColumn(&UserPackageSubscription{}, "YYCVersion") {
		return 0, fmt.Errorf("user package subscription table or YYC version field is missing")
	}
	now := helper.GetTimestamp()
	rows, err := db.Model(&UserPackageSubscription{}).
		Select("user_id, daily_quota_limit, package_emergency_quota_limit, yyc_version").
		Where("status = ? AND package_type = ? AND quota_metric = ? AND started_at <= ? AND (expires_at = 0 OR expires_at > ?)",
			UserPackageSubscriptionStatusActive, ServicePackageTypeYYCQuota, ServicePackageQuotaMetricYYC, now, now).
		Order("user_id ASC").Rows()
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	limit := big.NewInt(yycJavaScriptSafeIntegerMax)
	negativeLimit := big.NewInt(-yycJavaScriptSafeIntegerMax)
	var currentUser string
	hasCurrentUser := false
	var dailyTotal, emergencyTotal big.Int
	var unsafeUsers int64
	checkCurrent := func() {
		if dailyTotal.Cmp(limit) > 0 || dailyTotal.Cmp(negativeLimit) < 0 || emergencyTotal.Cmp(limit) > 0 || emergencyTotal.Cmp(negativeLimit) < 0 {
			unsafeUsers++
		}
	}
	for rows.Next() {
		var userID string
		var daily, emergency int64
		var version int16
		if err := rows.Scan(&userID, &daily, &emergency, &version); err != nil {
			return unsafeUsers, err
		}
		if hasCurrentUser && currentUser != userID {
			checkCurrent()
			dailyTotal.SetInt64(0)
			emergencyTotal.SetInt64(0)
		}
		currentUser, hasCurrentUser = userID, true
		normalizedDaily, err := NormalizeYYCAmount(daily, version)
		if err != nil {
			return unsafeUsers, err
		}
		normalizedEmergency, err := NormalizeYYCAmount(emergency, version)
		if err != nil {
			return unsafeUsers, err
		}
		dailyTotal.Add(&dailyTotal, big.NewInt(normalizedDaily))
		emergencyTotal.Add(&emergencyTotal, big.NewInt(normalizedEmergency))
	}
	if err := rows.Err(); err != nil {
		return unsafeUsers, err
	}
	if hasCurrentUser {
		checkCurrent()
	}
	return unsafeUsers, nil
}

func inspectRetryableYYCNotificationPayloads(db *gorm.DB) (overflowRows, unsafeRows int64, err error) {
	if db == nil || !db.Migrator().HasTable(&UserNotificationEvent{}) || !db.Migrator().HasColumn(&UserNotificationEvent{}, "YYCVersion") {
		return 0, 0, fmt.Errorf("notification event table or YYC version field is missing")
	}
	rows, err := db.Model(&UserNotificationEvent{}).
		Select("yyc_version, event_type, payload").
		Where("event_type IN ? AND status IN ?", []string{UserNotificationEventTypeTopupFulfilled, UserNotificationEventTypeBalanceLow}, []string{UserNotificationEventStatusPending, UserNotificationEventStatusFailed, UserNotificationEventStatusProcessing}).Rows()
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var version int16
		var eventType, payload string
		if err := rows.Scan(&version, &eventType, &payload); err != nil {
			return overflowRows, unsafeRows, err
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(payload), &data); err != nil {
			return overflowRows, unsafeRows, fmt.Errorf("decode %s notification: %w", eventType, err)
		}
		keys := []string{"quota"}
		if eventType == UserNotificationEventTypeBalanceLow {
			keys = []string{"balance", "threshold"}
		}
		overflow, unsafe := false, false
		for _, key := range keys {
			value, parseErr := strconv.ParseInt(string(data[key]), 10, 64)
			if errors.Is(parseErr, strconv.ErrRange) {
				overflow = true
				continue
			}
			if parseErr != nil {
				return overflowRows, unsafeRows, fmt.Errorf("%s notification requires integer %s", eventType, key)
			}
			converted, convertErr := NormalizeYYCAmount(value, version)
			if convertErr != nil {
				overflow = true
				continue
			}
			if converted > yycJavaScriptSafeIntegerMax || converted < -yycJavaScriptSafeIntegerMax {
				unsafe = true
			}
		}
		if overflow {
			overflowRows++
		}
		if unsafe {
			unsafeRows++
		}
	}
	if err := rows.Err(); err != nil {
		return overflowRows, unsafeRows, err
	}
	return overflowRows, unsafeRows, nil
}

func hasYYCMigration(db *gorm.DB, scope, version string) bool {
	if db == nil || !db.Migrator().HasTable(&SchemaMigration{}) {
		return false
	}
	var count int64
	return db.Model(&SchemaMigration{}).Where("scope = ? AND version = ?", scope, version).Count(&count).Error == nil && count > 0
}

func expectedYYCScale(value, expected float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && math.Abs(value-expected) <= 0.000001
}

func countYYCAssetRowsWithNoncurrentVersion(db *gorm.DB) (int64, error) {
	tables := []string{
		"users", "api_tokens", "platform_channels", "user_balance_lots",
		"user_quota_counters", "group_quota_counters", "user_package_usage_counters",
		"user_package_subscriptions", "service_packages", "topup_plans",
		"entitlement_products", "user_balance_notification_states", "channel_model_cost_rates",
	}
	var total int64
	for _, table := range tables {
		if !db.Migrator().HasTable(table) || !db.Migrator().HasColumn(table, "yyc_version") {
			return total, fmt.Errorf("YYC current-asset table or version field is missing: %s", table)
		}
		var count int64
		if err := db.Table(table).Where("yyc_version <> ?", YYCLedgerCurrentVersion).Count(&count).Error; err != nil {
			return total, err
		}
		total += count
	}
	return total, nil
}

func checkYYCBillingRates(db *gorm.DB, runtimeUSDScale float64, expectedUSDScale int64, blockers *[]string) error {
	if !db.Migrator().HasTable(&BillingCurrency{}) {
		*blockers = append(*blockers, "计费币种表缺失")
		return nil
	}
	var rates []BillingCurrency
	if err := db.Where("code IN ?", []string{BillingCurrencyCodeUSD, BillingCurrencyCodeYYC}).Find(&rates).Error; err != nil {
		return err
	}
	foundUSD, foundYYC := false, false
	for _, rate := range rates {
		switch strings.ToUpper(strings.TrimSpace(rate.Code)) {
		case BillingCurrencyCodeUSD:
			foundUSD = true
			if rate.Status != BillingCurrencyStatusEnabled || !expectedYYCScale(rate.ChargeRate, float64(expectedUSDScale)) || !expectedYYCScale(rate.ChargeRate, runtimeUSDScale) {
				*blockers = append(*blockers, "数据库 USD 折算率与当前 YYC 基准不一致")
			}
		case BillingCurrencyCodeYYC:
			foundYYC = true
			if rate.Status != BillingCurrencyStatusEnabled || !expectedYYCScale(rate.ChargeRate, 1) {
				*blockers = append(*blockers, "数据库 YYC 折算率不是已启用的 1")
			}
		}
	}
	if !foundUSD {
		*blockers = append(*blockers, "数据库缺少 USD 计费基准")
	}
	if !foundYYC {
		*blockers = append(*blockers, "数据库缺少 YYC 计费基准")
	}
	var option Option
	err := db.First(&option, "key = ?", "QuotaPerUnit").Error
	if err == nil {
		value, parseErr := strconv.ParseFloat(strings.TrimSpace(option.Value), 64)
		if parseErr != nil || !expectedYYCScale(value, float64(expectedUSDScale)) || !expectedYYCScale(value, runtimeUSDScale) {
			*blockers = append(*blockers, "system_settings 中 QuotaPerUnit 与当前 YYC 运行基准不一致")
		}
	} else if err != gorm.ErrRecordNotFound {
		return err
	} else if !expectedYYCScale(config.QuotaPerUnit, float64(expectedUSDScale)) {
		*blockers = append(*blockers, "QuotaPerUnit 未持久化且运行配置与当前 YYC 基准不一致")
	}
	return nil
}
