package model

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func migrateYYCAssetCutoverMain(tx *gorm.DB) error {
	if tx == nil {
		return fmt.Errorf("database handle is nil")
	}
	if !hasYYCMigration(tx, migrationScopeMain, yycMainVersionMigration) ||
		!hasYYCMigration(tx, migrationScopeMain, "202612151050_yyc_cost_rate_version") {
		return fmt.Errorf("YYC ledger preparation migrations have not completed")
	}
	freshAtCurrentBase, err := isFreshYYCInstallAtCurrentBase(tx)
	if err != nil {
		return err
	}
	if freshAtCurrentBase {
		if err := persistCurrentYYCScale(tx); err != nil {
			return err
		}
		return setYYCVersionDefaults(tx, mainYYCVersionedModels)
	}
	if err := validateYYCCutoverSource(tx); err != nil {
		return err
	}
	if err := ensureYYCCutoverCapacity(tx); err != nil {
		return err
	}
	if err := applyYYCCutoverAmounts(tx); err != nil {
		return err
	}
	if err := updateYYCBillingRatesForCutover(tx); err != nil {
		return err
	}
	if err := persistCurrentYYCScale(tx); err != nil {
		return err
	}
	return setYYCVersionDefaults(tx, mainYYCVersionedModels)
}

func persistCurrentYYCScale(tx *gorm.DB) error {
	value := strconv.FormatInt(YYCLedgerV2USDScale, 10)
	if err := tx.Model(&Option{}).Where("key = ?", "QuotaPerUnit").Update("value", value).Error; err != nil {
		return err
	}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).Create(&Option{
		Key: "QuotaPerUnit", Value: value,
	}).Error
}

func isFreshYYCInstallAtCurrentBase(tx *gorm.DB) (bool, error) {
	var rates []BillingCurrency
	if err := tx.Where("code IN ?", []string{BillingCurrencyCodeUSD, BillingCurrencyCodeYYC}).Find(&rates).Error; err != nil {
		return false, err
	}
	if len(rates) != 2 {
		return false, nil
	}
	for _, rate := range rates {
		switch normalizeBillingCurrencyCode(rate.Code) {
		case BillingCurrencyCodeUSD:
			if rate.Status != BillingCurrencyStatusEnabled || !expectedYYCScale(rate.ChargeRate, float64(YYCLedgerV2USDScale)) {
				return false, nil
			}
		case BillingCurrencyCodeYYC:
			if rate.Status != BillingCurrencyStatusEnabled || !expectedYYCScale(rate.ChargeRate, 1) {
				return false, nil
			}
		}
	}
	var option Option
	err := tx.First(&option, "key = ?", "QuotaPerUnit").Error
	if err == nil {
		value, parseErr := strconv.ParseFloat(strings.TrimSpace(option.Value), 64)
		if parseErr != nil || !expectedYYCScale(value, float64(YYCLedgerV2USDScale)) {
			return false, nil
		}
	} else if err != gorm.ErrRecordNotFound {
		return false, err
	}
	for _, item := range []any{&TopupOrder{}, &UserBalanceLotTransaction{}, &Redemption{}, &RedemptionIssueAuditLog{}, &UserNotificationEvent{}, &PublisherSettlementDelivery{}} {
		if !tx.Migrator().HasTable(item) {
			return false, fmt.Errorf("fresh-install check table is missing: %T", item)
		}
		var count int64
		if err := tx.Model(item).Count(&count).Error; err != nil {
			return false, err
		}
		if count > 0 {
			return false, nil
		}
	}
	for _, item := range mainYYCVersionedModels {
		if !tx.Migrator().HasTable(item) || !tx.Migrator().HasColumn(item, "YYCVersion") {
			return false, fmt.Errorf("fresh-install check YYC version field missing: %T", item)
		}
		var noncurrent int64
		if err := tx.Model(item).Where("yyc_version <> ?", YYCLedgerCurrentVersion).Count(&noncurrent).Error; err != nil {
			return false, err
		}
		if noncurrent > 0 {
			return false, nil
		}
	}
	return true, nil
}

func migrateYYCLedgerCutoverLog(tx *gorm.DB) error {
	if tx == nil || !hasYYCMigration(tx, migrationScopeLog, yycLogVersionMigration) {
		return fmt.Errorf("YYC log preparation migration has not completed")
	}
	check := inspectYYCLedgerDatabase(tx, "log", logYYCVersionedModels, logYYCAmountColumns, migrationScopeLog, yycLogVersionMigration)
	if check.MissingTables > 0 || check.InspectionErrors > 0 {
		return fmt.Errorf("YYC log cutover could not inspect all historical amount fields")
	}
	if check.RowsWithUnsupported > 0 {
		return fmt.Errorf("YYC log cutover found unsupported accounting versions")
	}
	if check.OverflowRiskRows > 0 {
		return fmt.Errorf("YYC log cutover found %d amounts that overflow during conversion", check.OverflowRiskRows)
	}
	if check.DisplayUnsafeAmountRows > 0 {
		return fmt.Errorf("YYC log cutover found %d amounts outside the JavaScript safe-integer range", check.DisplayUnsafeAmountRows)
	}
	return setYYCVersionDefaults(tx, logYYCVersionedModels)
}

func validateYYCCutoverSource(tx *gorm.DB) error {
	var currencies []BillingCurrency
	if err := tx.Where("code IN ?", []string{BillingCurrencyCodeUSD, BillingCurrencyCodeYYC}).Find(&currencies).Error; err != nil {
		return err
	}
	if len(currencies) != 2 {
		return fmt.Errorf("standard USD and YYC billing rates are required")
	}
	for _, currency := range currencies {
		switch normalizeBillingCurrencyCode(currency.Code) {
		case BillingCurrencyCodeUSD:
			if currency.Status != BillingCurrencyStatusEnabled || !expectedYYCScale(currency.ChargeRate, float64(YYCLedgerV1USDScale)) {
				return fmt.Errorf("USD billing rate is not the enabled 500,000 YYC preparation baseline")
			}
		case BillingCurrencyCodeYYC:
			if currency.Status != BillingCurrencyStatusEnabled || !expectedYYCScale(currency.ChargeRate, 1) {
				return fmt.Errorf("YYC billing rate is not the enabled unit baseline")
			}
		}
	}
	var option Option
	err := tx.First(&option, "key = ?", "QuotaPerUnit").Error
	if err == nil {
		value, parseErr := strconv.ParseFloat(strings.TrimSpace(option.Value), 64)
		if parseErr != nil || !expectedYYCScale(value, float64(YYCLedgerV1USDScale)) {
			return fmt.Errorf("persisted QuotaPerUnit is nonstandard and blocks automatic conversion")
		}
	} else if err != gorm.ErrRecordNotFound {
		return err
	}
	for _, item := range mainYYCVersionedModels {
		if !tx.Migrator().HasTable(item) || !tx.Migrator().HasColumn(item, "YYCVersion") {
			return fmt.Errorf("required YYC version column is missing on %T", item)
		}
		var nonLegacy int64
		if err := tx.Model(item).Where("yyc_version <> ?", YYCLedgerVersionV1).Count(&nonLegacy).Error; err != nil {
			return err
		}
		if nonLegacy > 0 {
			return fmt.Errorf("%T contains rows outside the expected version 1 baseline", item)
		}
	}
	return nil
}

func ensureYYCCutoverCapacity(tx *gorm.DB) error {
	// inspectYYCLedgerDatabase below checks all integer and decimal amounts,
	// including historical orders, redemption snapshots and current limits.
	if !tx.Migrator().HasTable(&ChannelModelCostRate{}) || !tx.Migrator().HasColumn(&ChannelModelCostRate{}, "YYCVersion") {
		return fmt.Errorf("required YYC procurement cost table or version field is missing")
	}
	var invalidCostRates int64
	if err := tx.Model(&ChannelModelCostRate{}).
		Where("yyc_version = ? AND (unit_cost_yyc < 0 OR unit_cost_yyc > ?)", YYCLedgerVersionV1, math.MaxFloat64/2).
		Count(&invalidCostRates).Error; err != nil {
		return fmt.Errorf("check YYC procurement cost conversion range: %w", err)
	}
	if invalidCostRates > 0 {
		return fmt.Errorf("%d procurement cost quotes are invalid or exceed the YYC conversion range", invalidCostRates)
	}
	var unresolvedDeliveries int64
	if err := tx.Model(&PublisherSettlementDelivery{}).Where("status IN ?", []string{
		PublisherSettlementDeliveryStatusPrepared,
		PublisherSettlementDeliveryStatusReady,
		PublisherSettlementDeliveryStatusException,
	}).Count(&unresolvedDeliveries).Error; err != nil {
		return err
	}
	if unresolvedDeliveries > 0 {
		return fmt.Errorf("%d publisher settlement deliveries must be resolved before YYC cutover", unresolvedDeliveries)
	}
	amountCheck := inspectYYCLedgerDatabase(tx, "main", mainYYCVersionedModels, mainYYCAmountColumns, migrationScopeMain, yycMainVersionMigration)
	if amountCheck.MissingTables > 0 || amountCheck.InspectionErrors > 0 {
		return fmt.Errorf("YYC asset cutover could not inspect all historical amount fields")
	}
	if amountCheck.RowsWithUnsupported > 0 {
		return fmt.Errorf("YYC asset cutover found unsupported accounting versions")
	}
	if amountCheck.OverflowRiskRows > 0 {
		return fmt.Errorf("YYC asset cutover found %d historical amounts that overflow during conversion", amountCheck.OverflowRiskRows)
	}
	if amountCheck.DisplayUnsafeAmountRows > 0 {
		return fmt.Errorf("YYC asset cutover found %d amounts outside the JavaScript safe-integer range", amountCheck.DisplayUnsafeAmountRows)
	}
	if amountCheck.NonIntegerAmountRows > 0 {
		return fmt.Errorf("YYC asset cutover found %d redemption snapshots that are not integer amounts", amountCheck.NonIntegerAmountRows)
	}
	if unsafeUsers, err := countYYCUnsafeAvailableBalanceAggregates(tx); err != nil {
		return fmt.Errorf("check YYC balance aggregates: %w", err)
	} else if unsafeUsers > 0 {
		return fmt.Errorf("%d users would have spendable YYC balances outside the JavaScript safe-integer range", unsafeUsers)
	}
	if unsafeTokens, err := countYYCUnsafeTokenAggregates(tx); err != nil {
		return fmt.Errorf("check YYC token aggregates: %w", err)
	} else if unsafeTokens > 0 {
		return fmt.Errorf("%d API Tokens would have YYC totals outside the JavaScript safe-integer range", unsafeTokens)
	}
	if unsafeUsers, err := countYYCUnsafePackageQuotaAggregates(tx); err != nil {
		return fmt.Errorf("check YYC package aggregates: %w", err)
	} else if unsafeUsers > 0 {
		return fmt.Errorf("%d users would have active package quota totals outside the JavaScript safe-integer range", unsafeUsers)
	}
	if overflowRows, unsafeRows, err := inspectRetryableYYCNotificationPayloads(tx); err != nil {
		return fmt.Errorf("inspect retryable YYC notification payloads: %w", err)
	} else if overflowRows > 0 || unsafeRows > 0 {
		return fmt.Errorf("retryable YYC notifications include %d conversion overflows and %d unsafe amounts", overflowRows, unsafeRows)
	}
	return nil
}

// One entry per asset table. Historical amounts are inspected but never rewritten.
var yycV2Assets = []struct {
	table   string
	where   string
	columns []string
}{
	{"users", "", []string{"used_quota", "low_balance_threshold"}},
	{"api_tokens", "", []string{"remain_quota", "used_quota"}},
	{"platform_channels", "", []string{"used_quota"}},
	{"user_balance_lots", "", []string{"total_amount", "used_amount", "remaining_amount"}},
	{"user_quota_counters", "", []string{"reserved_quota", "consumed_quota"}},
	{"group_quota_counters", "", []string{"reserved_quota", "consumed_quota"}},
	{"user_package_usage_counters", "metric = 'yyc'", []string{"limit_amount", "consumed_amount", "reserved_amount"}},
	{"user_package_subscriptions", "quota_metric = 'yyc'", []string{"period_limit", "daily_quota_limit", "package_emergency_quota_limit"}},
	{"service_packages", "quota_metric = 'yyc'", []string{"period_limit", "daily_quota_limit", "package_emergency_quota_limit"}},
	{"topup_plans", "UPPER(quota_currency) = 'YYC'", []string{"quota_amount"}},
	{"entitlement_products", "UPPER(quota_currency) = 'YYC' AND quota_metric = 'yyc'", []string{"quota_amount"}},
	{"user_balance_notification_states", "", []string{"last_balance", "threshold"}},
	{"channel_model_cost_rates", "", []string{"unit_cost_yyc"}},
}

func applyYYCCutoverAmounts(tx *gorm.DB) error {
	for _, update := range yycV2Assets {
		if !tx.Migrator().HasTable(update.table) || !tx.Migrator().HasColumn(update.table, "yyc_version") {
			return fmt.Errorf("required YYC asset table or version field is missing: %s", update.table)
		}
		for _, column := range update.columns {
			query := fmt.Sprintf("UPDATE %s SET %s = %s * 2 WHERE yyc_version = ?", update.table, column, column)
			if update.where != "" {
				query += " AND " + update.where
			}
			if err := tx.Exec(query, YYCLedgerVersionV1).Error; err != nil {
				return fmt.Errorf("convert YYC amount %s.%s: %w", update.table, column, err)
			}
		}
		if err := tx.Table(update.table).Where("yyc_version = ?", YYCLedgerVersionV1).Update("yyc_version", YYCLedgerVersionV2).Error; err != nil {
			return fmt.Errorf("mark YYC version on %s: %w", update.table, err)
		}
	}
	return nil
}

func updateYYCBillingRatesForCutover(tx *gorm.DB) error {
	rows := make([]BillingCurrency, 0)
	if err := tx.Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		code := normalizeBillingCurrencyCode(row.Code)
		if code == BillingCurrencyCodeYYC {
			continue
		}
		if row.ChargeRate < 0 || math.IsNaN(row.ChargeRate) || math.IsInf(row.ChargeRate, 0) || math.IsInf(row.ChargeRate*2, 0) {
			return fmt.Errorf("billing currency %s has a nonstandard charge rate", code)
		}
		if row.ChargeRate == 0 && row.Status == BillingCurrencyStatusEnabled {
			return fmt.Errorf("enabled billing currency %s has no charge rate", code)
		}
		if row.ChargeRate == 0 {
			continue
		}
		if err := tx.Model(&BillingCurrency{}).Where("code = ?", row.Code).Update("charge_rate", row.ChargeRate*2).Error; err != nil {
			return err
		}
	}
	return nil
}

func setYYCVersionDefaults(tx *gorm.DB, models []any) error {
	for _, item := range models {
		if !tx.Migrator().HasTable(item) {
			return fmt.Errorf("required YYC version table is missing: %T", item)
		}
		if !tx.Migrator().HasColumn(item, "YYCVersion") {
			return fmt.Errorf("required YYC version column is missing: %T", item)
		}
		if err := tx.Migrator().AlterColumn(item, "YYCVersion"); err != nil {
			return fmt.Errorf("update YYC version default for %T: %w", item, err)
		}
	}
	return nil
}
