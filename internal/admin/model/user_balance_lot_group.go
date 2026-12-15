package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// Run after the YYC v2 cutover. A source must prove the owner, group and
// original credit. An absent or disabled group does not erase that evidence.
// Compare v1 amounts by halving the even v2 total to avoid bigint overflow.
func migrateBalanceLotGroupOwnership(tx *gorm.DB) error {
	if !hasYYCMigration(tx, migrationScopeMain, yycMainCutoverMigration) {
		return fmt.Errorf("balance group ownership requires the YYC v2 asset cutover")
	}
	for _, field := range []struct {
		row  any
		name string
	}{{&UserBalanceLot{}, "GroupID"}, {&Redemption{}, "ArchivedAt"}} {
		if !tx.Migrator().HasColumn(field.row, field.name) {
			if err := tx.Migrator().AddColumn(field.row, field.name); err != nil {
				return err
			}
		}
	}
	return backfillBalanceLotGroups(tx)
}

func backfillBalanceLotGroups(tx *gorm.DB) error {
	if err := tx.Exec(`
		UPDATE user_balance_lots AS l SET group_id = TRIM(o.group_id)
		FROM topup_orders AS o
		WHERE l.source_type = ? AND l.source_id = o.id AND l.user_id = o.user_id
		  AND TRIM(l.user_id) <> '' AND TRIM(l.source_id) <> '' AND TRIM(l.group_id) = ''
		  AND o.business_type = ? AND o.status = ? AND TRIM(o.group_id) <> ''
		  AND l.yyc_version = 2 AND l.total_amount > 0
		  AND ((o.yyc_version = 2 AND o.quota = l.total_amount)
		    OR (o.yyc_version = 1 AND l.total_amount % 2 = 0 AND o.quota = l.total_amount / 2))
	`, UserBalanceLotSourceTopup, TopupOrderBusinessBalance, TopupOrderStatusFulfilled).Error; err != nil {
		return err
	}
	return tx.Exec(`
		UPDATE user_balance_lots AS l SET group_id = COALESCE(NULLIF(TRIM(r.group_id_snapshot), ''), TRIM(r.group_id))
		FROM redemptions AS r
		WHERE l.source_type = ? AND l.source_id = r.id AND l.user_id = r.redeemed_by_user_id
		  AND TRIM(l.user_id) <> '' AND TRIM(l.source_id) <> '' AND TRIM(l.group_id) = ''
		  AND r.status = ? AND r.redeemed_time > 0 AND r.product_kind = ?
		  AND (TRIM(r.group_id_snapshot) <> '' OR TRIM(r.group_id) <> '')
		  AND (COALESCE(TRIM(r.group_id_snapshot), '') = '' OR COALESCE(TRIM(r.group_id), '') = ''
		    OR TRIM(r.group_id_snapshot) = TRIM(r.group_id))
		  AND UPPER(TRIM(r.quota_currency_snapshot)) = 'YYC'
		  AND l.yyc_version = 2 AND l.total_amount > 0
		  AND ((r.yyc_version = 2 AND r.quota_amount_snapshot = l.total_amount)
		    OR (r.yyc_version = 1 AND l.total_amount % 2 = 0 AND r.quota_amount_snapshot = l.total_amount / 2))
	`, UserBalanceLotSourceRedeem, RedemptionCodeStatusUsed, EntitlementProductKindBalance).Error
}

// Authorization checks that a group is enabled before routing. Settlement
// keeps the actual routed group even if it was disabled during the request.
// An empty group is the account-wide scope used by public offers.
func balanceLotsForGroup(query *gorm.DB, groupID string) *gorm.DB {
	if groupID == "" {
		return query
	}
	return query.Where("(group_id = ? AND source_type IN ?) OR source_type = ?", groupID,
		[]string{UserBalanceLotSourceTopup, UserBalanceLotSourceRedeem}, UserBalanceLotSourceCommunityOfferRefund)
}

const (
	BalanceGroupEnabled    = "enabled"
	BalanceGroupDisabled   = "disabled"
	BalanceGroupMissing    = "missing"
	BalanceGroupUnverified = "unverified"
	BalanceGroupShared     = "shared"
)

// Populate presentation fields without using a mutable product or order to
// infer ownership. Unverified and unavailable lots remain in account totals.
func PopulateBalanceLotGroups(db *gorm.DB, lots []UserBalanceLot) error {
	ids := make([]string, 0, len(lots))
	groups := make(map[string]GroupCatalog)
	for i := range lots {
		id := strings.TrimSpace(lots[i].GroupID)
		lots[i].GroupID = id
		if _, seen := groups[id]; id != "" && !seen {
			groups[id] = GroupCatalog{}
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		var rows []GroupCatalog
		if err := db.Select("id", "name", "enabled").Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return err
		}
		for _, g := range rows {
			groups[strings.TrimSpace(g.Id)] = g
		}
	}
	for i := range lots {
		lot := &lots[i]
		g := groups[lot.GroupID]
		lot.GroupName = strings.TrimSpace(g.Name)
		switch {
		case lot.SourceType == UserBalanceLotSourceCommunityOfferRefund:
			lot.GroupStatus = BalanceGroupShared
		case lot.GroupID == "":
			lot.GroupStatus = BalanceGroupUnverified
		case g.Id == "":
			lot.GroupStatus = BalanceGroupMissing
		case !g.Enabled:
			lot.GroupStatus = BalanceGroupDisabled
		default:
			lot.GroupStatus = BalanceGroupEnabled
		}
	}
	return nil
}
