package model

import (
	"context"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestBalanceLotGroupMigrationRequiresOriginalEvidence(t *testing.T) {
	db, _ := prepareYYCLedgerPreflightDBs(t, t.Name())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Reproduce an existing installation, including old rows before the DDL.
	must(db.Exec("ALTER TABLE user_balance_lots DROP COLUMN group_id").Error)
	must(db.Exec("ALTER TABLE redemptions DROP COLUMN archived_at").Error)
	must(db.Create(&User{Id: "owner", Username: "owner", Group: "never-infer"}).Error)
	expected := make(map[string]string)
	seed := func(source, id, want string) {
		t.Helper()
		must(db.Omit("GroupID").Create(&UserBalanceLot{
			Id: id, UserID: "owner", SourceType: source, SourceID: id, TotalAmount: 100, UsedAmount: 20, RemainingAmount: 80,
			GrantedAt: 123, ExpiresAt: 456, UpdatedAt: 100,
		}).Error)
		expected[id] = want
	}
	for _, tc := range []struct {
		id, owner, group, status, want string
		version                        int16
		quota                          int64
	}{
		{"v1", "owner", "past", "fulfilled", "past", 1, 50},
		{"no-plan", "owner", "gone", "fulfilled", "gone", 2, 100},
		{"wrong-owner", "other", "wrong", "fulfilled", "", 2, 100},
		{"wrong-amount", "owner", "wrong", "fulfilled", "", 1, 100},
		{"not-fulfilled", "owner", "wrong", "paid", "", 2, 100},
		{"no-group", "owner", "", "fulfilled", "", 2, 100},
	} {
		must(db.Create(&TopupOrder{Id: tc.id, UserID: tc.owner, TransactionID: tc.id, GroupID: tc.group, Status: tc.status,
			BusinessType: TopupOrderBusinessBalance, Quota: tc.quota, YYCVersion: tc.version}).Error)
		seed(UserBalanceLotSourceTopup, tc.id, tc.want)
	}
	for _, tc := range []struct {
		id, owner, group, snapshot, want string
		status                           int
	}{
		{"match", "owner", "g", "g", "g", 3},
		{"snapshot", "owner", "", "a", "a", 3},
		{"conflict", "owner", "a", "b", "", 3},
		{"unclaimed", "owner", "a", "a", "", 1},
		{"not-owner", "other", "a", "a", "", 3},
	} {
		must(db.Omit("ArchivedAt").Create(&Redemption{Id: tc.id, Code: tc.id, GroupID: tc.group, GroupIDSnapshot: tc.snapshot, ProductKind: EntitlementProductKindBalance,
			QuotaAmountSnapshot: decimal.NewFromInt(50), QuotaCurrencySnapshot: BillingCurrencyCodeYYC, YYCVersion: 1,
			Status: tc.status, RedeemedTime: 123, RedeemedByUserId: tc.owner}).Error)
		seed(UserBalanceLotSourceRedeem, tc.id, tc.want)
	}
	seed(UserBalanceLotSourceRedeem, "missing", "")
	seed(UserBalanceLotSourceCommunityOfferRefund, "refund", "")
	must(db.Transaction(migrateBalanceLotGroupOwnership))
	must(db.Model(&TopupOrder{}).Where("id = ?", "v1").Update("group_id", "new").Error)
	must(db.Transaction(migrateBalanceLotGroupOwnership))
	var rows []UserBalanceLot
	must(db.Find(&rows).Error)
	if len(rows) != len(expected) {
		t.Fatal("unexpected lot count")
	}
	for _, row := range rows {
		if row.GroupID != expected[row.Id] || row.TotalAmount != 100 || row.RemainingAmount != 80 || row.UsedAmount != 20 || row.GrantedAt != 123 || row.ExpiresAt != 456 || row.UpdatedAt != 100 {
			t.Errorf("migrated lot %+v, expected group %q and unchanged amounts/timestamps", row, expected[row.Id])
		}
	}
	var count int64
	must(db.Model(&UserBalanceLotTransaction{}).Count(&count).Error)
	if count != 0 {
		t.Fatalf("backfill generated %d transactions", count)
	}
}

func TestBalanceLotScopeFollowsOriginalIDAndGroupAvailability(t *testing.T) {
	db := newUserEntitlementModelsTestDB(t)
	seedEntitlementGroup(t, db, "a", "Original", "deepseek-chat")
	seedEntitlementGroup(t, db, "b", "Other", "qwen-plus")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Create(&TopupOrder{Id: "order", TransactionID: "tx", UserID: "u", GroupID: "a", Status: TopupOrderStatusPaid, Quota: 75, MaxConcurrencyPerUser: 3}).Error)
	for _, first := range []bool{true, false} {
		_, created, err := FulfillTopupOrderWithDB(db, "order")
		must(err)
		if created != first {
			t.Fatalf("unexpected fulfillment %v", created)
		}
	}
	check := func(want string) {
		t.Helper()
		got, err := getUserEffectiveGroupWithDB(db, "u")
		must(err)
		if got != want {
			t.Fatalf("effective group %q want %q", got, want)
		}
		payload, err := BuildUserEntitlementModelsWithDB(context.Background(), db, "u")
		must(err)
		if want == "" {
			if len(payload.Models) != 0 {
				t.Fatalf("unexpected access: %+v", payload)
			}
		} else if len(payload.Models) != 1 || len(payload.ByModel["deepseek-chat"]) != 1 || payload.ByModel["deepseek-chat"][0].GroupID != want {
			t.Fatalf("wrong model sources: %+v", payload)
		}
		amount, err := GetEffectiveUserBalanceAmountWithDB(db, "u", 100)
		must(err)
		if amount != 75 {
			t.Fatalf("account amount %d", amount)
		}
	}
	check("a")
	must(db.Model(&TopupOrder{}).Where("id = ?", "order").Update("group_id", "b").Error)
	check("a")
	if _, created, err := FulfillTopupOrderWithDB(db, "order"); err == nil || created {
		t.Fatalf("conflicting replay created=%v err=%v", created, err)
	}
	ent, err := GetActiveTopupConcurrencyEntitlementForGroupWithDB(db, "u", "a")
	must(err)
	if ent.MaxConcurrencyPerUser != 3 || ent.GroupID != "a" {
		t.Fatalf("concurrency grant %+v", ent)
	}
	if _, err = GetActiveTopupConcurrencyEntitlementForGroupWithDB(db, "u", "b"); err != gorm.ErrRecordNotFound {
		t.Fatalf("wrong group concurrency %v", err)
	}
	must(db.Where("id = ?", "order").Delete(&TopupOrder{}).Error)
	check("a")
	must(db.Model(&GroupCatalog{}).Where("id = ?", "a").Update("enabled", false).Error)
	check("")
	if amount, err := GetEffectiveUserBalanceAmountForGroupWithDB(db, "u", "a", 100); err != nil || amount != 0 {
		t.Fatalf("disabled group amount %d: %v", amount, err)
	}
	must(db.Where("id = ?", "a").Delete(&GroupCatalog{}).Error)
	seedEntitlementGroup(t, db, "replacement", "Original", "qwen-plus")
	check("")
	must(db.Create(&GroupCatalog{Id: "a", Name: "Restored", Enabled: true}).Error)
	check("a")
	got, err := ConsumeUserBalanceLotsForGroupWithDB(db, "u", "b", 75, 100)
	must(err)
	if got != 0 {
		t.Fatalf("other group spent %d", got)
	}
	got, err = ConsumeUserBalanceLotsForGroupWithDB(db, "u", "a", 75, 100)
	must(err)
	if got != 75 {
		t.Fatalf("original group spent %d", got)
	}
}

func TestBalanceLotCreditRejectsConflictingReplays(t *testing.T) {
	db := newUserEntitlementModelsTestDB(t)
	original := UserBalanceLotCreditInput{UserID: "u", GroupID: "a", SourceType: UserBalanceLotSourceTopup, SourceID: "source", TotalAmount: 100}
	for i := 0; i < 5; i++ {
		input := original
		switch i {
		case 2:
			input.UserID = "other"
		case 3:
			input.GroupID = "b"
		case 4:
			input.TotalAmount++
		}
		_, created, err := CreditUserBalanceLotWithDB(db, input)
		if created != (i == 0) || (err != nil) != (i > 1) {
			t.Fatalf("replay %d created=%v err=%v", i, created, err)
		}
	}
	var n int64
	if err := db.Model(&UserBalanceLotTransaction{}).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("transactions: %d %v", n, err)
	}
}

func TestSharedRefundAndUnknownBalanceNeverGrantAGroup(t *testing.T) {
	db := newUserEntitlementModelsTestDB(t)
	seedEntitlementGroup(t, db, "a", "Group A", "deepseek-chat")
	seedEntitlementGroup(t, db, "b", "Group B", "qwen-plus")
	credit := func(id, source, group string, expires int64) {
		t.Helper()
		if _, _, err := CreditUserBalanceLotWithDB(db, UserBalanceLotCreditInput{UserID: "u", SourceID: id, SourceType: source, GroupID: group, TotalAmount: 50, GrantedAt: 1, ExpiresAt: expires}); err != nil {
			t.Fatal(err)
		}
	}
	credit("unknown", UserBalanceLotSourceTopup, "", 101)
	credit("shared", UserBalanceLotSourceCommunityOfferRefund, "", 103)
	if sources, err := listUserEntitlementSourcesWithDB(db, "u", 100); err != nil || len(sources) > 0 {
		t.Fatalf("unexpected grants %+v err %v", sources, err)
	}
	credit("a1", UserBalanceLotSourceTopup, "a", 102)
	credit("b1", UserBalanceLotSourceRedeem, "b", 0)
	for _, group := range []string{"a", "b", ""} {
		want := int64(100)
		if group == "" {
			want = 200
		}
		if amount, err := GetEffectiveUserBalanceAmountForGroupWithDB(db, "u", group, 100); err != nil || amount != want {
			t.Fatalf("scope %s amount %d err %v", group, amount, err)
		}
	}
	if n, err := ConsumeUserBalanceLotsForGroupWithDB(db, "u", "a", 60, 100); err != nil || n != 60 {
		t.Fatalf("group consumption %d %v", n, err)
	}
	if n, err := ConsumeUserBalanceLotsWithDB(db, "u", 10, 100); err != nil || n != 10 {
		t.Fatalf("public offer consumption %d %v", n, err)
	}
	var rows []UserBalanceLot
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"unknown": 40, "a1": 0, "b1": 50, "shared": 40}
	for _, lot := range rows {
		if lot.RemainingAmount != want[strings.TrimSpace(lot.SourceID)] {
			t.Errorf("wrong consumption order %+v", lot)
		}
	}
}
