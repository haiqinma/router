package model

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newChannelCircuitBreakerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&ChannelCircuitBreakerState{}, &ChannelCircuitBreakerEvent{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	return db
}

func TestRecordChannelCircuitBreakerWritesEvents(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-1", "low_success_rate", 0.25, 12345); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateHalfOpen, ""); err != nil {
		t.Fatalf("record half-open: %v", err)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateRecovered, ""); err != nil {
		t.Fatalf("record recovered: %v", err)
	}

	rows, err := ListChannelCircuitBreakerEventsWithDB(db, "channel-1", 10)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("event count = %d, want 3: %+v", len(rows), rows)
	}
	if rows[2].Event != ChannelCircuitBreakerStateOpen || rows[2].SuccessRate != 0.25 || rows[2].RecoverAfter != 12345 {
		t.Fatalf("open event = %+v", rows[2])
	}
	if rows[0].Event != ChannelCircuitBreakerStateRecovered {
		t.Fatalf("latest event = %+v, want recovered", rows[0])
	}
}

func TestRecordChannelCircuitBreakerOpenAndRecovered(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-1", "low_success_rate", 0.25, 12345); err != nil {
		t.Fatalf("record open: %v", err)
	}
	row, err := getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if row.State != ChannelCircuitBreakerStateOpen || row.Reason != "low_success_rate" || row.SuccessRate != 0.25 || row.RecoverAfter != 12345 {
		t.Fatalf("open state = %+v, want low success rate open row", row)
	}

	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateRecovered, ""); err != nil {
		t.Fatalf("record recovered: %v", err)
	}
	row, err = getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get recovered state: %v", err)
	}
	if row.State != ChannelCircuitBreakerStateRecovered || row.RecoveredAt == 0 {
		t.Fatalf("recovered state = %+v, want recovered with recovered_at", row)
	}
}

func TestRecordChannelCircuitBreakerCanceledOnlyUpdatesOpenState(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-1", "low_success_rate", 0.25, 12345); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateCanceled, "insufficient balance"); err != nil {
		t.Fatalf("record canceled: %v", err)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateRecovered, ""); err != nil {
		t.Fatalf("record recovered after canceled: %v", err)
	}
	row, err := getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if row.State != ChannelCircuitBreakerStateCanceled || row.Reason != "insufficient balance" {
		t.Fatalf("state = %+v, want canceled and not overwritten by recovery", row)
	}
}

func TestRecordChannelCircuitBreakerCanceledCreatesState(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateCanceled, ChannelCircuitBreakerReasonInsufficientBalance); err != nil {
		t.Fatalf("record canceled: %v", err)
	}
	row, err := getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if !IsInsufficientBalanceCircuitBreakerState(row) {
		t.Fatalf("state = %+v, want insufficient-balance canceled", row)
	}
	events, err := ListChannelCircuitBreakerEventsWithDB(db, "channel-1", 10)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("event count = %d, want 1: %+v", len(events), events)
	}
	if events[0].Event != ChannelCircuitBreakerStateCanceled || events[0].Reason != ChannelCircuitBreakerReasonInsufficientBalance {
		t.Fatalf("event = %+v, want insufficient-balance canceled", events[0])
	}
}

func TestRecordInsufficientBalanceChannelCircuitBreakerRecoveredUpdatesCanceledState(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateCanceled, ChannelCircuitBreakerReasonInsufficientBalance); err != nil {
		t.Fatalf("record canceled: %v", err)
	}
	if err := recordInsufficientBalanceChannelCircuitBreakerRecoveredWithDB(db, "channel-1"); err != nil {
		t.Fatalf("record insufficient-balance recovered: %v", err)
	}
	row, err := getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if row.State != ChannelCircuitBreakerStateRecovered || row.RecoveredAt == 0 {
		t.Fatalf("state = %+v, want recovered with recovered_at", row)
	}
	events, err := ListChannelCircuitBreakerEventsWithDB(db, "channel-1", 10)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("event count = %d, want 2: %+v", len(events), events)
	}
	if events[0].Event != ChannelCircuitBreakerStateRecovered || events[0].Reason != ChannelCircuitBreakerReasonInsufficientBalance {
		t.Fatalf("latest event = %+v, want insufficient-balance recovered", events[0])
	}
}

func TestRecordInsufficientBalanceChannelCircuitBreakerStoresRecoveryTarget(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)
	if err := recordInsufficientBalanceChannelCircuitBreakerWithDB(db, "channel-1", "gpt-5", "vendor-gpt-5", "/v1/responses", "quota exhausted"); err != nil {
		t.Fatalf("record insufficient balance state failed: %v", err)
	}
	row, err := getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get state failed: %v", err)
	}
	if !IsInsufficientBalanceCircuitBreakerState(row) {
		t.Fatalf("state should be recognized as insufficient balance: %+v", row)
	}
	if row.ReasonCode != ChannelCircuitBreakerReasonCodeInsufficientBalance || row.FailureModel != "gpt-5" || row.FailureUpstreamModel != "vendor-gpt-5" || row.FailureEndpoint != "/v1/responses" {
		t.Fatalf("unexpected recovery target: %+v", row)
	}
}

func TestRestoreInsufficientBalanceChannelIfAutoDisabledProtectsManualDisable(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)
	if err := db.AutoMigrate(&PlatformChannel{}); err != nil {
		t.Fatalf("AutoMigrate platform channel: %v", err)
	}
	channel := PlatformChannel{Id: "channel-1", Name: "test-channel", Status: ChannelStatusAutoDisabled}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if err := recordInsufficientBalanceChannelCircuitBreakerWithDB(db, channel.Id, "gpt-5", "gpt-5", "/v1/responses", "quota exhausted"); err != nil {
		t.Fatalf("record insufficient balance: %v", err)
	}
	restored, err := restoreInsufficientBalanceChannelIfAutoDisabledWithDB(db, channel.Id)
	if err != nil || !restored {
		t.Fatalf("restore channel result=%t err=%v, want restored", restored, err)
	}
	if err := db.Model(&PlatformChannel{}).Where("id = ?", channel.Id).Update("status", ChannelStatusManuallyDisabled).Error; err != nil {
		t.Fatalf("manually disable channel: %v", err)
	}
	if err := recordInsufficientBalanceChannelCircuitBreakerWithDB(db, channel.Id, "gpt-5", "gpt-5", "/v1/responses", "quota exhausted"); err != nil {
		t.Fatalf("record second insufficient balance: %v", err)
	}
	restored, err = restoreInsufficientBalanceChannelIfAutoDisabledWithDB(db, channel.Id)
	if err != nil || restored {
		t.Fatalf("manual-disabled channel restore result=%t err=%v, want skipped", restored, err)
	}
	var stored PlatformChannel
	if err := db.First(&stored, "id = ?", channel.Id).Error; err != nil {
		t.Fatalf("load channel: %v", err)
	}
	if stored.Status != ChannelStatusManuallyDisabled {
		t.Fatalf("channel status=%d, want manually disabled", stored.Status)
	}
}

func TestDisableInsufficientBalanceChannelRecordsTargetAndPreservesManualDisable(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)
	if err := db.AutoMigrate(&PlatformChannel{}); err != nil {
		t.Fatalf("AutoMigrate platform channel: %v", err)
	}
	channel := PlatformChannel{Id: "channel-1", Name: "test-channel", Status: ChannelStatusEnabled}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	disabled, err := disableInsufficientBalanceChannelWithDB(db, channel.Id, "gpt-5", "vendor-gpt-5", "/v1/responses", "quota exhausted")
	if err != nil || !disabled {
		t.Fatalf("disable channel result=%t err=%v, want disabled", disabled, err)
	}
	state, err := getChannelCircuitBreakerStateWithDB(db, channel.Id)
	if err != nil {
		t.Fatalf("load circuit breaker state: %v", err)
	}
	if !IsInsufficientBalanceCircuitBreakerState(state) || state.FailureModel != "gpt-5" || state.FailureUpstreamModel != "vendor-gpt-5" || state.FailureEndpoint != "/v1/responses" {
		t.Fatalf("unexpected insufficient-balance state: %+v", state)
	}
	if err := db.Model(&PlatformChannel{}).Where("id = ?", channel.Id).Update("status", ChannelStatusManuallyDisabled).Error; err != nil {
		t.Fatalf("manually disable channel: %v", err)
	}
	disabled, err = disableInsufficientBalanceChannelWithDB(db, channel.Id, "gpt-4.1", "gpt-4.1", "/v1/chat/completions", "quota exhausted")
	if err != nil || disabled {
		t.Fatalf("manually disabled channel result=%t err=%v, want no change", disabled, err)
	}
	state, err = getChannelCircuitBreakerStateWithDB(db, channel.Id)
	if err != nil {
		t.Fatalf("reload circuit breaker state: %v", err)
	}
	if state.FailureModel != "gpt-5" {
		t.Fatalf("manual disable replaced prior recovery target: %+v", state)
	}
}

func TestRecordChannelCircuitBreakerRecoveredUpdatesHalfOpenState(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-1", "low_success_rate", 0.25, 12345); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateHalfOpen, ""); err != nil {
		t.Fatalf("record half-open: %v", err)
	}
	row, err := getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get half-open state: %v", err)
	}
	if row.State != ChannelCircuitBreakerStateHalfOpen || row.RecoveredAt != 0 {
		t.Fatalf("half-open state = %+v, want half-open without recovered_at", row)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-1", ChannelCircuitBreakerStateRecovered, ""); err != nil {
		t.Fatalf("record recovered: %v", err)
	}

	row, err = getChannelCircuitBreakerStateWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("get recovered state: %v", err)
	}
	if row.State != ChannelCircuitBreakerStateRecovered || row.RecoveredAt == 0 {
		t.Fatalf("recovered state = %+v, want recovered with recovered_at", row)
	}
}

func TestListOpenChannelCircuitBreakerStates(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-1", "low_success_rate", 0.25, 12345); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-2", "low_success_rate", 0.75, 12346); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-2", ChannelCircuitBreakerStateRecovered, ""); err != nil {
		t.Fatalf("record recovered: %v", err)
	}

	rows, err := listOpenChannelCircuitBreakerStatesWithDB(db)
	if err != nil {
		t.Fatalf("list open: %v", err)
	}
	if len(rows) != 1 || rows[0].ChannelId != "channel-1" {
		t.Fatalf("open rows = %+v, want channel-1 only", rows)
	}
}

func TestListHalfOpenChannelCircuitBreakerStates(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-1", "low_success_rate", 0.25, 12345); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-2", "low_success_rate", 0.75, 12346); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := updateChannelCircuitBreakerStateWithDB(db, "channel-2", ChannelCircuitBreakerStateHalfOpen, ""); err != nil {
		t.Fatalf("record half-open: %v", err)
	}

	rows, err := listHalfOpenChannelCircuitBreakerStatesWithDB(db)
	if err != nil {
		t.Fatalf("list half-open: %v", err)
	}
	if len(rows) != 1 || rows[0].ChannelId != "channel-2" {
		t.Fatalf("half-open rows = %+v, want channel-2 only", rows)
	}
}

func TestListChannelCircuitBreakerStatesByChannelIDs(t *testing.T) {
	db := newChannelCircuitBreakerTestDB(t)

	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-1", "low_success_rate", 0.25, 12345); err != nil {
		t.Fatalf("record open: %v", err)
	}
	if err := recordChannelCircuitBreakerOpenWithDB(db, "channel-2", "low_success_rate", 0.75, 12346); err != nil {
		t.Fatalf("record open: %v", err)
	}

	rows, err := ListChannelCircuitBreakerStatesByChannelIDsWithDB(db, []string{"channel-2", "channel-2", "missing", ""})
	if err != nil {
		t.Fatalf("list by ids: %v", err)
	}
	if len(rows) != 1 || rows[0].ChannelId != "channel-2" {
		t.Fatalf("rows = %+v, want channel-2 only", rows)
	}
}
