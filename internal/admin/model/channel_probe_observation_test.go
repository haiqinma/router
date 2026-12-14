package model

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestClaimChannelProbeBucketIsIdempotentAcrossRepeatedScans(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&ChannelProbeObservation{}); err != nil {
		t.Fatalf("migrate observations: %v", err)
	}

	claimed, err := ClaimChannelProbeBucket(db, "personal:channel-1", "owner-1", 1800000000, "model-a", "/v1/chat/completions", 1800000300)
	if err != nil || !claimed {
		t.Fatalf("first claim = %v, %v, want true", claimed, err)
	}
	claimed, err = ClaimChannelProbeBucket(db, "personal:channel-1", "owner-1", 1800000000, "model-a", "/v1/chat/completions", 1800000301)
	if err != nil || claimed {
		t.Fatalf("duplicate claim = %v, %v, want false", claimed, err)
	}

	var count int64
	if err := db.Model(&ChannelProbeObservation{}).Count(&count).Error; err != nil {
		t.Fatalf("count observations: %v", err)
	}
	if count != 1 {
		t.Fatalf("observation count = %d, want 1", count)
	}
}

func TestMarkStaleChannelProbeBucketsMissed(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&ChannelProbeObservation{}); err != nil {
		t.Fatalf("migrate observations: %v", err)
	}
	bucketStart := int64(1800000000)
	firstStart := bucketStart + 30
	claimed, err := ClaimChannelProbeBucket(db, "channel-1", "owner-1", bucketStart, "model-a", "/v1/chat/completions", firstStart)
	if err != nil || !claimed {
		t.Fatalf("initial claim = %v, %v, want true", claimed, err)
	}
	claimed, err = ClaimChannelProbeBucket(db, "channel-2", "owner-2", bucketStart, "model-b", "/v1/responses", firstStart+60)
	if err != nil || !claimed {
		t.Fatalf("recent claim = %v, %v, want true", claimed, err)
	}
	updated, err := MarkStaleChannelProbeBucketsMissed(db, firstStart+channelProbeStaleAfterSeconds)
	if err != nil || updated != 1 {
		t.Fatalf("MarkStaleChannelProbeBucketsMissed() = %d, %v, want 1", updated, err)
	}

	var observation ChannelProbeObservation
	if err := db.Where("channel_id = ? AND bucket_start = ?", "channel-1", bucketStart).First(&observation).Error; err != nil {
		t.Fatalf("read observation: %v", err)
	}
	if observation.State != ChannelProbeObservationMissed || observation.CompletedAt != firstStart+channelProbeStaleAfterSeconds {
		t.Fatalf("stale observation = %+v, want missed with completion time", observation)
	}
	observation = ChannelProbeObservation{}
	if err := db.Where("channel_id = ? AND bucket_start = ?", "channel-2", bucketStart).First(&observation).Error; err != nil {
		t.Fatalf("read recent observation: %v", err)
	}
	if observation.State != ChannelProbeObservationPending {
		t.Fatalf("recent observation state = %q, want pending", observation.State)
	}
}

func TestReconcileChannelModelAvailabilityAlertsOnlyOnMissingTransition(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&ChannelModelAvailability{}); err != nil {
		t.Fatalf("migrate availability: %v", err)
	}
	configured := []ChannelModel{{Model: "logical-model", UpstreamModel: "upstream-model"}}
	scan := func(ts int64, returned string, success bool, wantState string, wantAlerts int) {
		t.Helper()
		newlyMissing, err := ReconcileChannelModelAvailability(db, "channel-1", configured, []ChannelModel{{Model: returned}}, map[string]bool{"upstream-model": success}, ts)
		var saved ChannelModelAvailability
		if err != nil || len(newlyMissing) != wantAlerts {
			t.Fatalf("scan %d: events=%v err=%v", ts, newlyMissing, err)
		}
		if err := db.First(&saved).Error; err != nil || saved.State != wantState {
			t.Fatalf("scan %d: saved=%+v err=%v", ts, saved, err)
		}
	}
	scan(300, "other", false, ChannelModelAvailabilityUnverified, 0)
	scan(600, "other", false, ChannelModelAvailabilityUnverified, 0)
	scan(900, "upstream-model", false, ChannelModelAvailabilityPresent, 0)
	scan(1200, "other", false, channelModelAvailabilitySuspect, 0)
	scan(1201, "other", false, channelModelAvailabilitySuspect, 0)
	scan(1500, "other", false, ChannelModelAvailabilityMissing, 1)
	scan(1800, "other", false, ChannelModelAvailabilityMissing, 0)
	scan(2100, "upstream-model", false, ChannelModelAvailabilityPresent, 0)
	scan(2400, "other", false, channelModelAvailabilitySuspect, 0)
	scan(2700, "other", true, ChannelModelAvailabilityUnverified, 0)
	scan(3000, "upstream-model", false, ChannelModelAvailabilityPresent, 0)
	configured[0].UpstreamModel = "new-alias"
	scan(3300, "other", false, ChannelModelAvailabilityUnverified, 0)
}

func TestPruneUnpublishedChannelAvailability(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&ChannelModelAvailability{}, &ChannelModel{}); err != nil {
		t.Fatal(err)
	}
	configured := []ChannelModel{{ChannelId: "platform", Model: "draft", Selected: true}, {ChannelId: "platform", Model: "live", Selected: true, PublishEnabled: true}}
	if err := db.Create(&configured).Error; err != nil {
		t.Fatal(err)
	}
	for _, key := range [][2]string{{"platform", "draft"}, {"platform", "live"}, {"personal:one", "mine"}} {
		if err := db.Create(&ChannelModelAvailability{ChannelID: key[0], Model: key[1], State: ChannelModelAvailabilityMissing}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := PruneUnpublishedChannelAvailability(db); err != nil {
		t.Fatal(err)
	}
	var models []string
	if err := db.Model(&ChannelModelAvailability{}).Order("model").Pluck("model", &models).Error; err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0] != "live" || models[1] != "mine" {
		t.Fatalf("remaining models: %v", models)
	}
}
