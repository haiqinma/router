package model

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openGroupChannelRecordTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&GroupCatalog{}, &GroupChannel{}, &PlatformChannel{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	if err := db.Create(&GroupCatalog{Id: "group-1", Name: "group-1", Enabled: true}).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	return db
}

func TestListGroupChannelRowsDoesNotDeleteMissingChannelBinding(t *testing.T) {
	db := openGroupChannelRecordTestDB(t)
	missing := GroupChannel{Group: "group-1", ChannelId: "missing-channel", Enabled: true}
	if err := db.Create(&missing).Error; err != nil {
		t.Fatalf("create orphan binding: %v", err)
	}

	rows, err := listGroupChannelRowsWithDB(db, "group-1")
	if err != nil {
		t.Fatalf("list group channels: %v", err)
	}
	if len(rows) != 1 || rows[0].ChannelId != missing.ChannelId {
		t.Fatalf("rows = %#v, want the orphan binding preserved", rows)
	}
	var count int64
	if err := db.Model(&GroupChannel{}).Where("channel_id = ?", missing.ChannelId).Count(&count).Error; err != nil {
		t.Fatalf("count binding: %v", err)
	}
	if count != 1 {
		t.Fatalf("orphan binding count = %d, want 1", count)
	}
}

func TestReplaceGroupChannelItemsOnlyRemovesExplicitlyUnboundRows(t *testing.T) {
	db := openGroupChannelRecordTestDB(t)
	channels := []PlatformChannel{
		{Id: "channel-1", Name: "channel-1", Status: ChannelStatusEnabled},
		{Id: "channel-2", Name: "channel-2", Status: ChannelStatusEnabled},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatalf("create channels: %v", err)
	}
	if err := db.Create(&[]GroupChannel{
		{Group: "group-1", ChannelId: "channel-1", Enabled: true, Priority: 1},
		{Group: "group-1", ChannelId: "channel-2", Enabled: true, Priority: 2},
	}).Error; err != nil {
		t.Fatalf("create bindings: %v", err)
	}

	if err := replaceGroupChannelRowsWithItemsDB(db, "group-1", []GroupChannelItem{
		{Id: "channel-1", Bound: false},
	}); err != nil {
		t.Fatalf("replace channel items: %v", err)
	}
	rows, err := listGroupChannelRowsWithDB(db, "group-1")
	if err != nil {
		t.Fatalf("list group channels: %v", err)
	}
	if len(rows) != 1 || rows[0].ChannelId != "channel-2" {
		t.Fatalf("rows = %#v, want only channel-2", rows)
	}
}

func TestReplaceGroupChannelItemsPreservesDisabledBinding(t *testing.T) {
	db := openGroupChannelRecordTestDB(t)
	channel := PlatformChannel{Id: "channel-disabled", Name: "channel-disabled", Status: ChannelStatusManuallyDisabled}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatalf("create disabled channel: %v", err)
	}
	if err := db.Create(&GroupChannel{Group: "group-1", ChannelId: channel.Id, Enabled: true, Priority: 4}).Error; err != nil {
		t.Fatalf("create binding: %v", err)
	}

	if err := replaceGroupChannelRowsWithItemsDB(db, "group-1", []GroupChannelItem{
		{Id: channel.Id, Bound: true, Priority: ptrInt64(9)},
	}); err != nil {
		t.Fatalf("update disabled channel binding: %v", err)
	}
	rows, err := listGroupChannelRowsWithDB(db, "group-1")
	if err != nil {
		t.Fatalf("list group channels: %v", err)
	}
	if len(rows) != 1 || !rows[0].Enabled || rows[0].Priority != 9 {
		t.Fatalf("rows = %#v, want the disabled channel binding retained", rows)
	}
}

func TestListGroupChannelsIncludesDisabledBoundChannel(t *testing.T) {
	db := openGroupModelBindingTestDB(t)
	if err := db.Create(&GroupCatalog{Id: "group-1", Name: "group-1", Enabled: true}).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	channel := PlatformChannel{Id: "channel-disabled", Name: "channel-disabled", Status: ChannelStatusManuallyDisabled}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatalf("create disabled channel: %v", err)
	}
	if err := db.Create(&GroupChannel{Group: "group-1", ChannelId: channel.Id, Enabled: true}).Error; err != nil {
		t.Fatalf("create group binding: %v", err)
	}
	if err := db.Create(&GroupChannel{Group: "group-1", ChannelId: "orphan-channel", Enabled: true}).Error; err != nil {
		t.Fatalf("create orphan group binding: %v", err)
	}

	items, err := listGroupChannelsWithDB(db, "group-1", true)
	if err != nil {
		t.Fatalf("list group channels: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want disabled and orphan bindings shown", len(items))
	}
	if !items[0].Bound || items[0].Status != ChannelStatusManuallyDisabled {
		t.Fatalf("items[0] = %#v, want disabled bound channel shown", items[0])
	}
	if !items[1].Bound || items[1].Status != ChannelStatusUnknown || items[1].Id != "orphan-channel" {
		t.Fatalf("items[1] = %#v, want orphan binding shown for explicit cleanup", items[1])
	}
}

func TestSyncGroupChannelRowsPreservesDisabledAndOrphanBindings(t *testing.T) {
	db := openGroupChannelRecordTestDB(t)
	channels := []PlatformChannel{
		{Id: "active", Name: "active", Status: ChannelStatusEnabled},
		{Id: "disabled", Name: "disabled", Status: ChannelStatusManuallyDisabled},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatalf("create channels: %v", err)
	}
	if err := db.Create(&[]GroupChannel{
		{Group: "group-1", ChannelId: "active", Enabled: true},
		{Group: "group-1", ChannelId: "disabled", Enabled: true},
		{Group: "group-1", ChannelId: "missing", Enabled: true},
	}).Error; err != nil {
		t.Fatalf("create bindings: %v", err)
	}

	if err := syncGroupChannelRowsByChannelIDsDB(db, "group-1", nil); err != nil {
		t.Fatalf("sync empty active channel set: %v", err)
	}
	rows, err := listGroupChannelRowsWithDB(db, "group-1")
	if err != nil {
		t.Fatalf("list group channels: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %#v, want disabled and orphan bindings retained", rows)
	}
}

func ptrInt64(value int64) *int64 {
	return &value
}
