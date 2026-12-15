package model

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestResolveBalanceCreditExpiresAt(t *testing.T) {
	base := int64(1776073942) // 2026-04-13 15:12:22 UTC+8

	if got := ResolveBalanceCreditExpiresAt(base, 0); got != 0 {
		t.Fatalf("validity=0 should never expire, got %d", got)
	}

	wantThreeDays := base + 3*86400
	if got := ResolveBalanceCreditExpiresAt(base, 3); got != wantThreeDays {
		t.Fatalf("validity=3 expected %d, got %d", wantThreeDays, got)
	}
}

func TestEnsureUserBalanceLotAmountColumnsBackfillsLegacyYYCColumns(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE user_balance_lots (
			id char(36) PRIMARY KEY,
			user_id char(36) NOT NULL,
			source_type varchar(32) NOT NULL,
			source_id char(36) NOT NULL,
			total_yyc bigint NOT NULL DEFAULT 0,
			used_yyc bigint NOT NULL DEFAULT 0,
			remaining_yyc bigint NOT NULL DEFAULT 0,
			status varchar(16) NOT NULL DEFAULT 'active',
			granted_at bigint NOT NULL DEFAULT 0,
			expires_at bigint NOT NULL DEFAULT 0,
			expired_at bigint NOT NULL DEFAULT 0,
			created_at bigint,
			updated_at bigint
		)
	`).Error; err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO user_balance_lots (
			id, user_id, source_type, source_id, total_yyc, used_yyc, remaining_yyc, status
		) VALUES (
			'lot-1', 'user-1', 'topup_order', 'source-1', 1000, 200, 800, 'active'
		)
	`).Error; err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	if err := ensureUserBalanceLotAmountColumnsWithDB(db); err != nil {
		t.Fatalf("ensure columns: %v", err)
	}
	for _, column := range []string{"total_amount", "used_amount", "remaining_amount"} {
		if !db.Migrator().HasColumn(UserBalanceLotsTableName, column) {
			t.Fatalf("expected column %s to exist", column)
		}
	}

	row := UserBalanceLot{}
	if err := db.First(&row, "id = ?", "lot-1").Error; err != nil {
		t.Fatalf("load migrated row: %v", err)
	}
	if row.TotalAmount != 1000 {
		t.Fatalf("TotalAmount=%d, want 1000", row.TotalAmount)
	}
	if row.UsedAmount != 200 {
		t.Fatalf("UsedAmount=%d, want 200", row.UsedAmount)
	}
	if row.RemainingAmount != 800 {
		t.Fatalf("RemainingAmount=%d, want 800", row.RemainingAmount)
	}

	// A lot may have been consumed after the amount migration. The legacy
	// column still contains 800 when a later release builds the source index.
	if err := db.Exec("UPDATE user_balance_lots SET status = 'exhausted', used_amount = 1000, remaining_amount = 0").Error; err != nil {
		t.Fatal(err)
	}
	if err := ensureUserBalanceLotEntitlementSourceIndexWithDB(db); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&row, "id = ?", "lot-1").Error; err != nil || row.RemainingAmount != 0 || row.UsedAmount != 1000 {
		t.Fatalf("creating source index restored legacy funds: %+v, err=%v", row, err)
	}
}

func TestSumUserBalanceConsumedAmountWithDBUsesRequestedTimeRange(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&UserBalanceLotTransaction{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	rows := []UserBalanceLotTransaction{
		{
			Id:          "before",
			UserID:      "user-1",
			LotID:       "lot-1",
			SourceType:  UserBalanceLotSourceTopup,
			SourceID:    "source-1",
			TxType:      UserBalanceLotTxTypeConsume,
			DeltaAmount: -10,
			OccurredAt:  99,
		},
		{
			Id:          "consume-1",
			UserID:      "user-1",
			LotID:       "lot-1",
			SourceType:  UserBalanceLotSourceTopup,
			SourceID:    "source-1",
			TxType:      UserBalanceLotTxTypeConsume,
			DeltaAmount: -30,
			OccurredAt:  100,
		},
		{
			Id:          "consume-2",
			UserID:      "user-1",
			LotID:       "lot-2",
			SourceType:  UserBalanceLotSourceRedeem,
			SourceID:    "source-2",
			TxType:      UserBalanceLotTxTypeConsume,
			DeltaAmount: -20,
			OccurredAt:  199,
		},
		{
			YYCVersion:         YYCLedgerVersionV1,
			Id:                 "legacy-consume",
			UserID:             "user-1",
			LotID:              "lot-1",
			SourceType:         UserBalanceLotSourceTopup,
			SourceID:           "source-1",
			TxType:             UserBalanceLotTxTypeConsume,
			DeltaAmount:        -5,
			LotRemainingBefore: 25,
			LotRemainingAfter:  20,
			OccurredAt:         120,
		},
		{
			Id:          "credit",
			UserID:      "user-1",
			LotID:       "lot-1",
			SourceType:  UserBalanceLotSourceTopup,
			SourceID:    "source-1",
			TxType:      UserBalanceLotTxTypeCredit,
			DeltaAmount: 100,
			OccurredAt:  150,
		},
		{
			Id:          "after",
			UserID:      "user-1",
			LotID:       "lot-1",
			SourceType:  UserBalanceLotSourceTopup,
			SourceID:    "source-1",
			TxType:      UserBalanceLotTxTypeConsume,
			DeltaAmount: -40,
			OccurredAt:  200,
		},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("create transactions: %v", err)
	}

	consumed, err := SumUserBalanceConsumedAmountWithDB(db, "user-1", 100, 200)
	if err != nil {
		t.Fatalf("sum consumed amount: %v", err)
	}
	if consumed != 60 {
		t.Fatalf("consumed=%d, want 60 including normalized legacy YYC", consumed)
	}

	page, _, err := ListUserBalanceLotTransactionsPageWithDB(db, "user-1", "", "", 1, 100)
	if err != nil {
		t.Fatalf("list balance transactions: %v", err)
	}
	foundLegacy := false
	for _, row := range page {
		if row.Id != "legacy-consume" {
			continue
		}
		foundLegacy = true
		if row.DeltaAmount != -10 || row.LotRemainingBefore != 50 || row.LotRemainingAfter != 40 || row.YYCVersion != YYCLedgerVersionV1 {
			t.Fatalf("legacy transaction was not normalized for current display: %+v", row)
		}
	}
	if !foundLegacy {
		t.Fatal("legacy balance transaction is missing from the page")
	}
	stored := UserBalanceLotTransaction{}
	if err := db.First(&stored, "id = ?", "legacy-consume").Error; err != nil {
		t.Fatal(err)
	}
	if stored.DeltaAmount != -5 || stored.LotRemainingBefore != 25 || stored.LotRemainingAfter != 20 || stored.YYCVersion != YYCLedgerVersionV1 {
		t.Fatalf("display normalization modified the stored transaction: %+v", stored)
	}
}

func TestEnsureUserBalanceLotTransactionAmountColumnsBackfillsLegacyYYCColumn(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE user_balance_lot_transactions (
			id char(36) PRIMARY KEY,
			user_id char(36) NOT NULL,
			lot_id char(36) NOT NULL,
			source_type varchar(32) NOT NULL,
			source_id char(36) NOT NULL,
			tx_type varchar(16) NOT NULL,
			delta_yyc bigint NOT NULL DEFAULT 0,
			lot_remaining_before bigint NOT NULL DEFAULT 0,
			lot_remaining_after bigint NOT NULL DEFAULT 0,
			occurred_at bigint NOT NULL DEFAULT 0,
			created_at bigint,
			updated_at bigint
		)
	`).Error; err != nil {
		t.Fatalf("create legacy transaction table: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO user_balance_lot_transactions (
			id, user_id, lot_id, source_type, source_id, tx_type, delta_yyc,
			lot_remaining_before, lot_remaining_after, occurred_at
		) VALUES (
			'tx-1', 'user-1', 'lot-1', 'redemption', 'source-1', 'credit', 1000,
			0, 1000, 1776073942
		)
	`).Error; err != nil {
		t.Fatalf("insert legacy transaction row: %v", err)
	}

	if err := ensureUserBalanceLotTransactionAmountColumnsWithDB(db); err != nil {
		t.Fatalf("ensure transaction columns: %v", err)
	}
	if err := db.Migrator().AddColumn(&UserBalanceLotTransaction{}, "YYCVersion"); err != nil {
		t.Fatalf("ensure YYC version column: %v", err)
	}
	if !db.Migrator().HasColumn(UserBalanceLotTransactionsTableName, "delta_amount") {
		t.Fatalf("expected delta_amount column to exist")
	}

	row := UserBalanceLotTransaction{}
	if err := db.First(&row, "id = ?", "tx-1").Error; err != nil {
		t.Fatalf("load migrated transaction row: %v", err)
	}
	if row.DeltaAmount != 1000 {
		t.Fatalf("DeltaAmount=%d, want 1000", row.DeltaAmount)
	}

	created, err := CreateUserBalanceLotTransactionWithDB(db, UserBalanceLotTransactionInput{
		UserID:             "user-1",
		LotID:              "lot-1",
		SourceType:         UserBalanceLotSourceRedeem,
		SourceID:           "source-2",
		TxType:             UserBalanceLotTxTypeCredit,
		DeltaAmount:        2000,
		LotRemainingBefore: 1000,
		LotRemainingAfter:  3000,
		OccurredAt:         1776073943,
	})
	if err != nil {
		t.Fatalf("create transaction with migrated schema: %v", err)
	}
	if created.DeltaAmount != 2000 {
		t.Fatalf("created DeltaAmount=%d, want 2000", created.DeltaAmount)
	}
}

func TestListUserBalanceLotsPageWithDBAllowsAllHistoricalStatuses(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&UserBalanceLot{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	rows := []UserBalanceLot{
		{
			Id:              "lot-active",
			UserID:          "user-1",
			SourceType:      UserBalanceLotSourceTopup,
			SourceID:        "source-active",
			TotalAmount:     100,
			RemainingAmount: 20,
			Status:          UserBalanceLotStatusActive,
			GrantedAt:       30,
			CreatedAt:       300,
		},
		{
			Id:          "lot-exhausted",
			UserID:      "user-1",
			SourceType:  UserBalanceLotSourceTopup,
			SourceID:    "source-exhausted",
			TotalAmount: 100,
			UsedAmount:  100,
			Status:      UserBalanceLotStatusExhaust,
			GrantedAt:   20,
			CreatedAt:   200,
		},
		{
			Id:          "lot-expired",
			UserID:      "user-1",
			SourceType:  UserBalanceLotSourceRedeem,
			SourceID:    "source-expired",
			TotalAmount: 50,
			UsedAmount:  50,
			Status:      UserBalanceLotStatusExpired,
			GrantedAt:   40,
			CreatedAt:   100,
		},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("create rows: %v", err)
	}

	allRows, total, err := ListUserBalanceLotsPageWithDB(db, "user-1", "", "", 1, 20, false)
	if err != nil {
		t.Fatalf("list all rows: %v", err)
	}
	if total != 3 || len(allRows) != 3 {
		t.Fatalf("all status rows=%d total=%d, want 3/3", len(allRows), total)
	}
	if allRows[0].Id != "lot-expired" || allRows[1].Id != "lot-active" || allRows[2].Id != "lot-exhausted" {
		t.Fatalf("balance lots ordered by grant time=%v, want newest to oldest", []string{allRows[0].Id, allRows[1].Id, allRows[2].Id})
	}

	expiredRows, expiredTotal, err := ListUserBalanceLotsPageWithDB(db, "user-1", "", UserBalanceLotStatusExpired, 1, 20, false)
	if err != nil {
		t.Fatalf("list expired rows: %v", err)
	}
	if expiredTotal != 1 || len(expiredRows) != 1 || expiredRows[0].Id != "lot-expired" {
		t.Fatalf("expired rows=%+v total=%d, want lot-expired/1", expiredRows, expiredTotal)
	}
}
