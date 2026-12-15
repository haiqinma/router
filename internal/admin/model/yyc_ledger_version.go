package model

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/yeying-community/router/common/config"
	"gorm.io/gorm"
)

const (
	YYCLedgerVersionLegacy  int16 = 1
	YYCLedgerVersionNext    int16 = 2
	YYCLedgerCurrentVersion       = YYCLedgerVersionLegacy
	YYCLedgerLegacyUSDScale       = int64(500_000)
	YYCLedgerNextUSDScale         = int64(1_000_000)
	yycMainVersionMigration       = "202612151000_yyc_ledger_version"
	yycLogVersionMigration        = "202612151010_yyc_log_version"
)

var mainYYCVersionedModels = []any{
	&User{}, &Token{}, &PlatformChannel{}, &UserBalanceLot{},
	&UserBalanceLotTransaction{}, &TopupOrder{}, &TopupPlan{},
	&EntitlementProduct{}, &ServicePackage{}, &UserPackageSubscription{},
	&UserPackageUsageCounter{}, &UserQuotaCounter{}, &GroupQuotaCounter{},
	&Redemption{}, &RedemptionIssueAuditLog{}, &UserNotificationEvent{},
	&UserBalanceNotificationState{}, &PublisherSettlementDelivery{},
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
	"publisher_settlement_deliveries":  {"planned_quota", "charged_quota", "refunded_quota"},
}

var logYYCVersionedModels = []any{&Log{}, &BillingSettlement{}}

func migrateYYCLedgerVersionMain(tx *gorm.DB) error {
	return addYYCVersionColumns(tx, mainYYCVersionedModels)
}

func migrateYYCLedgerVersionLog(tx *gorm.DB) error {
	return addYYCVersionColumns(tx, logYYCVersionedModels)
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
	Database           string `json:"database"`
	MigrationApplied   bool   `json:"migration_applied"`
	VersionedTables    int    `json:"versioned_tables"`
	MissingTables      int    `json:"missing_tables"`
	RowsChecked        int64  `json:"rows_checked"`
	RowsWithNoncurrent int64  `json:"rows_with_noncurrent_version"`
	OverflowRiskRows   int64  `json:"overflow_risk_rows"`
	InspectionErrors   int    `json:"inspection_errors"`
}

type YYCLedgerPreflight struct {
	PreparationReady bool                  `json:"preparation_ready"`
	ReadOnly         bool                  `json:"read_only"`
	CurrentVersion   int16                 `json:"current_version"`
	CurrentUSDScale  int64                 `json:"current_yyc_per_usd"`
	TargetUSDScale   int64                 `json:"target_yyc_per_usd"`
	Main             YYCLedgerVersionCheck `json:"main"`
	Log              YYCLedgerVersionCheck `json:"log"`
	Blockers         []string              `json:"blockers"`
}

func BuildYYCLedgerPreflight(mainDB, logDB *gorm.DB, runtimeUSDScale float64) YYCLedgerPreflight {
	result := YYCLedgerPreflight{
		ReadOnly: true, CurrentVersion: YYCLedgerCurrentVersion,
		CurrentUSDScale: YYCLedgerLegacyUSDScale, TargetUSDScale: YYCLedgerNextUSDScale,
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
	result.Main = inspectYYCLedgerDatabase(mainDB, "main", mainYYCVersionedModels, mainYYCAmountColumns, migrationScopeMain, yycMainVersionMigration)
	logAmountColumns := map[string][]string{
		"event_logs":          {"quota", "billing_image_tool_charge_amount", "estimated_charge_amount"},
		"billing_settlements": {"charge_amount", "estimated_charge_amount", "charge_delta_amount"},
	}
	result.Log = inspectYYCLedgerDatabase(logDB, "log", logYYCVersionedModels, logAmountColumns, migrationScopeLog, yycLogVersionMigration)
	if !result.Main.MigrationApplied {
		result.Blockers = append(result.Blockers, "主库 YYC 版本迁移未完成")
	}
	if !result.Log.MigrationApplied {
		result.Blockers = append(result.Blockers, "日志库 YYC 版本迁移未完成")
	}
	if result.Main.RowsWithNoncurrent > 0 || result.Log.RowsWithNoncurrent > 0 {
		result.Blockers = append(result.Blockers, "存在未知 YYC 记账版本")
	}
	if result.Main.MissingTables > 0 || result.Log.MissingTables > 0 {
		result.Blockers = append(result.Blockers, "存在缺少 YYC 版本字段的账务表")
	}
	if result.Main.InspectionErrors > 0 || result.Log.InspectionErrors > 0 {
		result.Blockers = append(result.Blockers, "部分账务表无法完成只读检查")
	}
	if result.Main.OverflowRiskRows > 0 || result.Log.OverflowRiskRows > 0 {
		result.Blockers = append(result.Blockers, "存在翻倍后可能溢出的金额")
	}
	if !expectedYYCScale(runtimeUSDScale, float64(YYCLedgerLegacyUSDScale)) {
		result.Blockers = append(result.Blockers, "运行配置 USD 折算率与准备版基准不一致")
	}
	if err := checkYYCBillingRates(mainDB, runtimeUSDScale, &result.Blockers); err != nil {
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
	}
	for table, columns := range amountColumns {
		if !db.Migrator().HasTable(table) {
			continue
		}
		conditions := make([]string, 0, len(columns))
		args := make([]any, 0, len(columns)*2)
		for _, column := range columns {
			if !db.Migrator().HasColumn(table, column) {
				check.InspectionErrors++
				continue
			}
			conditions = append(conditions, fmt.Sprintf("%s > ? OR %s < ?", column, column))
			args = append(args, int64(math.MaxInt64/2), int64(math.MinInt64/2))
		}
		if len(conditions) == 0 {
			continue
		}
		var count int64
		query := "(" + strings.Join(conditions, ") OR (") + ")"
		if err := db.Table(table).Where(query, args...).Count(&count).Error; err != nil {
			check.InspectionErrors++
		} else {
			check.OverflowRiskRows += count
		}
	}
	for _, item := range []struct{ table, currency, amount string }{
		{"topup_plans", "quota_currency", "quota_amount"},
		{"entitlement_products", "quota_currency", "quota_amount"},
		{"redemptions", "quota_currency_snapshot", "quota_amount_snapshot"},
		{"redemption_issue_audit_logs", "quota_currency_snapshot", "quota_amount_snapshot"},
	} {
		if !db.Migrator().HasTable(item.table) {
			continue
		}
		if !db.Migrator().HasColumn(item.table, item.currency) || !db.Migrator().HasColumn(item.table, item.amount) {
			check.InspectionErrors++
			continue
		}
		var count int64
		query := fmt.Sprintf("UPPER(%s) = ? AND (%s > 4611686018427387903 OR %s < -4611686018427387904)", item.currency, item.amount, item.amount)
		if err := db.Table(item.table).Where(query, BillingCurrencyCodeYYC).Count(&count).Error; err != nil {
			check.InspectionErrors++
		} else {
			check.OverflowRiskRows += count
		}
	}
	return check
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

func checkYYCBillingRates(db *gorm.DB, runtimeUSDScale float64, blockers *[]string) error {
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
			if rate.Status != BillingCurrencyStatusEnabled || !expectedYYCScale(rate.ChargeRate, float64(YYCLedgerLegacyUSDScale)) || !expectedYYCScale(rate.ChargeRate, runtimeUSDScale) {
				*blockers = append(*blockers, "数据库 USD 折算率与已启用的 500,000 YYC 基准不一致")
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
		if parseErr != nil || !expectedYYCScale(value, float64(YYCLedgerLegacyUSDScale)) || !expectedYYCScale(value, runtimeUSDScale) {
			*blockers = append(*blockers, "system_settings 中 QuotaPerUnit 与 500,000 YYC 运行基准不一致")
		}
	} else if err != gorm.ErrRecordNotFound {
		return err
	} else if !expectedYYCScale(config.QuotaPerUnit, float64(YYCLedgerLegacyUSDScale)) {
		*blockers = append(*blockers, "QuotaPerUnit 未持久化且运行配置不是 500,000")
	}
	return nil
}
