package model

import (
	"fmt"

	"gorm.io/gorm"
)

// The first v2 migration updated the product face value and the underlying
// package, but left the subscription's period limit in v1 units. Only repair
// that exact pattern. The package remains the source of the published limit.
func repairYYCSubscriptionProductLimits(tx *gorm.DB) error {
	if !hasYYCMigration(tx, migrationScopeMain, yycMainCutoverMigration) {
		return fmt.Errorf("YYC asset cutover must precede subscription product repair")
	}
	return tx.Exec(`
  UPDATE entitlement_products AS p
     SET period_limit = s.period_limit
    FROM service_packages AS s
   WHERE p.id = s.id AND p.group_id = s.group_id AND p.period_type = s.period_type
     AND p.kind = 'subscription' AND UPPER(p.quota_currency) = 'YYC'
     AND p.quota_metric = 'yyc' AND s.quota_metric = 'yyc'
     AND p.yyc_version = 2 AND s.yyc_version = 2
     AND p.quota_amount = s.period_limit AND p.period_limit > 0
     AND CAST(p.period_limit AS NUMERIC) * 2 = s.period_limit`).Error
}

func countYYCSubscriptionProductMismatches(db *gorm.DB) (int64, error) {
	var n int64
	err := db.Raw(`
  SELECT COUNT(*) FROM entitlement_products p
  LEFT JOIN service_packages s ON s.id = p.id
  WHERE p.kind = 'subscription' AND p.quota_metric = 'yyc'
    AND (s.id IS NULL OR s.quota_metric <> 'yyc' OR UPPER(p.quota_currency) <> 'YYC'
      OR p.group_id <> s.group_id OR p.period_type <> s.period_type
      OR p.yyc_version <> s.yyc_version OR p.period_limit <> s.period_limit
      OR p.quota_amount <> s.period_limit)`).Scan(&n).Error
	return n, err
}

// The join compares a consistent statement snapshot even while balances change.
// Cast before scaling so preflight can report out-of-range historical values.
func countYYCBalanceLotMismatches(db *gorm.DB) (int64, error) {
	var n int64
	err := db.Raw(`
  WITH ledger AS (
   SELECT lot_id, user_id, SUM(` + yycAmountSQL("CAST(delta_amount AS NUMERIC)", "yyc_version") + `) AS net
     FROM user_balance_lot_transactions GROUP BY lot_id, user_id
  )
  SELECT COUNT(*) FROM user_balance_lots l
  LEFT JOIN ledger t ON t.lot_id = l.id AND t.user_id = l.user_id
  WHERE t.lot_id IS NULL OR t.net <> CAST(l.total_amount AS NUMERIC) - l.used_amount
     OR t.net <> l.remaining_amount`).Scan(&n).Error
	return n, err
}
