package model

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openBusinessFlowYYCTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	statements := []string{
		`CREATE TABLE users (id TEXT PRIMARY KEY, username TEXT)`,
		`CREATE TABLE groups (id TEXT PRIMARY KEY, name TEXT)`,
		`CREATE TABLE topup_orders (
			id TEXT PRIMARY KEY, user_id TEXT, username TEXT, status TEXT, source TEXT,
			provider_name TEXT, provider_order_id TEXT, amount REAL, currency TEXT,
			quota INTEGER, yyc_version INTEGER, transaction_id TEXT, status_message TEXT,
			paid_at INTEGER, redeemed_at INTEGER, created_at INTEGER, updated_at INTEGER
		)`,
		`CREATE TABLE redemptions (
			id TEXT PRIMARY KEY, redeemed_by_user_id TEXT, group_id TEXT, name TEXT,
			quota_amount_snapshot NUMERIC, quota_currency_snapshot TEXT, yyc_version INTEGER,
			redeemed_time INTEGER, created_time INTEGER, status INTEGER,
			entitlement_product_id TEXT
		)`,
		`INSERT INTO users (id, username) VALUES ('u1', 'user-one')`,
		`INSERT INTO groups (id, name) VALUES ('g1', 'default')`,
		`INSERT INTO topup_orders (id, user_id, status, source, quota, yyc_version, created_at) VALUES ('o1', 'u1', 'fulfilled', 'top_up_api', 125, 1, 10)`,
		`INSERT INTO redemptions (id, redeemed_by_user_id, group_id, name, quota_amount_snapshot, quota_currency_snapshot, yyc_version, redeemed_time, created_time, status, entitlement_product_id) VALUES ('r1', 'u1', 'g1', 'legacy-credits', 800, 'YYC', 1, 20, 10, 3, 'p1')`,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("setup sqlite: %v\n%s", err, statement)
		}
	}
	return db
}

func TestAdminBusinessFlowRecordsExposeCurrentYYCAmountsAndKeepSnapshots(t *testing.T) {
	db := openBusinessFlowYYCTestDB(t)

	orders, total, err := ListAdminTopupOrderRecordsPageWithDB(db, 1, 10, "", "", "")
	if err != nil {
		t.Fatalf("list admin top-up records: %v", err)
	}
	if total != 1 || len(orders) != 1 {
		t.Fatalf("top-up records total/length=%d/%d, want 1/1", total, len(orders))
	}
	if orders[0].CreditAmount != 125 || orders[0].YYCVersion != YYCLedgerVersionLegacy || orders[0].DisplayCreditAmount != 250 {
		t.Fatalf("top-up record amounts=%+v, want original 125 v1 and current 250", orders[0])
	}

	redemptions, redemptionTotal, err := ListAdminRedemptionRecordsPageWithDB(db, 1, 10, "", "")
	if err != nil {
		t.Fatalf("list admin redemption records: %v", err)
	}
	if redemptionTotal != 1 || len(redemptions) != 1 {
		t.Fatalf("redemption records total/length=%d/%d, want 1/1", redemptionTotal, len(redemptions))
	}
	if redemptions[0].CreditAmount != 800 || redemptions[0].YYCVersion != YYCLedgerVersionLegacy || redemptions[0].DisplayCreditAmount != 1600 {
		t.Fatalf("redemption record amounts=%+v, want original 800 v1 and current 1600", redemptions[0])
	}
	if redemptions[0].QuotaAmountSnapshot.String() != "800" {
		t.Fatalf("redemption snapshot=%s, want original 800", redemptions[0].QuotaAmountSnapshot)
	}

	orderDetail, err := GetAdminTopupOrderRecordByIDWithDB(db, "o1")
	if err != nil {
		t.Fatalf("get admin top-up record: %v", err)
	}
	if orderDetail.DisplayCreditAmount != 250 {
		t.Fatalf("top-up detail display amount=%d, want 250", orderDetail.DisplayCreditAmount)
	}
	redemptionDetail, err := GetAdminRedemptionRecordByIDWithDB(db, "r1")
	if err != nil {
		t.Fatalf("get admin redemption record: %v", err)
	}
	if redemptionDetail.DisplayCreditAmount != 1600 {
		t.Fatalf("redemption detail display amount=%d, want 1600", redemptionDetail.DisplayCreditAmount)
	}
}
