package model

import (
	"fmt"
	"strings"
	"time"

	"github.com/yeying-community/router/common/random"
	"github.com/yeying-community/router/internal/admin/healthtrend"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ChannelProbeObservationPending = "pending"
	ChannelProbeObservationSuccess = "success"
	ChannelProbeObservationFailure = "failure"
	ChannelProbeObservationSkipped = "skipped"
	ChannelProbeObservationMissed  = "missed"
	ChannelProbeSourceTraffic      = "traffic"
	ChannelProbeSourceAutomatic    = "automatic_probe"
	channelProbeStaleAfterSeconds  = int64(15 * 60)
)

// ChannelProbeObservation records one channel's health sample for a closed
// five-minute bucket. The unique bucket index makes scheduling idempotent
// across worker instances and restarts.
type ChannelProbeObservation struct {
	ID          string `json:"id" gorm:"type:char(36);primaryKey"`
	ChannelID   string `json:"channel_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_channel_probe_bucket,priority:1;index"`
	OwnerID     string `json:"owner_id,omitempty" gorm:"type:char(36);index"`
	BucketStart int64  `json:"bucket_start" gorm:"not null;uniqueIndex:idx_channel_probe_bucket,priority:2;index"`
	Source      string `json:"source" gorm:"type:varchar(32);not null;default:'automatic_probe';index"`
	State       string `json:"state" gorm:"type:varchar(16);not null;default:'pending';index"`
	Model       string `json:"model,omitempty" gorm:"type:varchar(255)"`
	Endpoint    string `json:"endpoint,omitempty" gorm:"type:varchar(255)"`
	Message     string `json:"message,omitempty" gorm:"type:text"`
	StartedAt   int64  `json:"started_at"`
	CompletedAt int64  `json:"completed_at"`
}

const (
	ChannelModelAvailabilityTableName  = "channel_model_availability"
	ChannelModelAvailabilityPresent    = "present"
	ChannelModelAvailabilityUnverified = "unverified"
	channelModelAvailabilitySuspect    = "suspect"
	ChannelModelAvailabilityMissing    = "missing"
)

type ChannelModelAvailability struct {
	ChannelID     string `json:"channel_id" gorm:"primaryKey;type:varchar(64)"`
	Model         string `json:"model" gorm:"primaryKey;type:varchar(255)"`
	UpstreamModel string `json:"upstream_model" gorm:"type:varchar(255);not null;default:''"`
	State         string `json:"state" gorm:"type:varchar(16);not null;index"`
	CheckedAt     int64  `json:"checked_at" gorm:"bigint;not null;index"`
	MissingSince  int64  `json:"missing_since" gorm:"bigint;not null;default:0"`
}

func (ChannelModelAvailability) TableName() string { return ChannelModelAvailabilityTableName }

// Success on a different model of the same channel cannot verify this mapping.
func LoadSuccessfulChannelModels(db, logDB *gorm.DB, channelID string, names []string, since int64, success map[string]bool) error {
	var tested []string
	if err := db.Model(&ChannelTest{}).Where("channel_id = ? AND tested_at >= ? AND supported = ? AND status = ?", channelID, since, true, ChannelTestStatusSupported).
		Where("upstream_model IN ?", names).Distinct().Pluck("upstream_model", &tested).Error; err != nil {
		return err
	}
	for _, name := range tested {
		success[name] = true
	}
	var probed []string
	if IsPersonalChannelCandidateID(channelID) {
		// For a personal channel the configured model is also the upstream model.
		if err := db.Model(&ChannelProbeObservation{}).Where("channel_id = ? AND completed_at >= ? AND state = ? AND model IN ?", channelID, since, ChannelProbeObservationSuccess, names).Distinct().Pluck("model", &probed).Error; err != nil {
			return err
		}
		for _, name := range probed {
			success[name] = true
		}
	}
	if logDB != nil {
		var used []string
		if err := logDB.Model(&Log{}).Where("channel_id = ? AND created_at >= ? AND type = ? AND actual_model_name IN ?", channelID, since, LogTypeConsume, names).Distinct().Pluck("actual_model_name", &used).Error; err != nil {
			return err
		}
		for _, name := range used {
			success[name] = true
		}
	}
	return nil
}

// A catalogue can establish disappearance only after listing the same mapping.
// Use the scan bucket to avoid counting two workers as two observations.
func ReconcileChannelModelAvailability(db *gorm.DB, channelID string, configured []ChannelModel, upstream []ChannelModel, recentSuccess map[string]bool, checkedAt int64) ([]ChannelModelAvailability, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	if len(upstream) == 0 {
		return nil, nil
	}
	returned := make(map[string]bool, len(upstream))
	for _, r := range upstream {
		returned[r.Model] = true
	}
	missing := make([]ChannelModelAvailability, 0)
	err := db.Transaction(func(tx *gorm.DB) error {
		if IsPersonalChannelCandidateID(channelID) {
			names := make([]string, 0, len(configured))
			for _, mapping := range configured {
				names = append(names, mapping.Model)
			}
			if err := prunePersonalModelAvailability(tx, channelID, names); err != nil {
				return err
			}
		}
		for _, mapping := range configured {
			name := strings.TrimSpace(mapping.Model)
			upstreamName := strings.TrimSpace(mapping.UpstreamModel)
			if upstreamName == "" {
				upstreamName = name
			}
			if name == "" {
				continue
			}
			initial := ChannelModelAvailability{ChannelID: channelID, Model: name, UpstreamModel: upstreamName, State: ChannelModelAvailabilityUnverified}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
				return err
			}
			var row ChannelModelAvailability
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("channel_id = ? AND model = ?", channelID, name).Take(&row).Error; err != nil {
				return err
			}
			if row.CheckedAt >= checkedAt {
				continue
			}
			if row.UpstreamModel != upstreamName {
				row = initial
			}
			previousState := row.State
			if returned[upstreamName] {
				row.State = ChannelModelAvailabilityPresent
				row.MissingSince = 0
			} else if recentSuccess[upstreamName] {
				row.State = ChannelModelAvailabilityUnverified
				row.MissingSince = 0
			} else {
				switch row.State {
				case ChannelModelAvailabilityPresent:
					row.State = channelModelAvailabilitySuspect
					row.MissingSince = checkedAt
				case channelModelAvailabilitySuspect:
					if healthtrend.BucketStart(checkedAt) > healthtrend.BucketStart(row.MissingSince) {
						row.State = ChannelModelAvailabilityMissing
					}
				}
			}
			newlyMissing := row.State == ChannelModelAvailabilityMissing && previousState == channelModelAvailabilitySuspect
			row.CheckedAt = checkedAt
			if err := tx.Save(&row).Error; err != nil {
				return err
			}
			if newlyMissing {
				missing = append(missing, row)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return missing, nil
}

func (ChannelProbeObservation) TableName() string { return "channel_probe_observations" }

func ClaimChannelProbeBucket(db *gorm.DB, channelID string, ownerID string, bucketStart int64, modelName string, endpoint string, now int64) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("database handle is nil")
	}
	channelID = strings.TrimSpace(channelID)
	if channelID == "" || bucketStart <= 0 {
		return false, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	row := ChannelProbeObservation{
		ID: random.GetUUID(), ChannelID: channelID, OwnerID: strings.TrimSpace(ownerID),
		BucketStart: bucketStart, Source: ChannelProbeSourceAutomatic,
		State: ChannelProbeObservationPending, Model: strings.TrimSpace(modelName),
		Endpoint: strings.TrimSpace(endpoint), StartedAt: now,
	}
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func MarkStaleChannelProbeBucketsMissed(db *gorm.DB, now int64) (int64, error) {
	if db == nil {
		return 0, fmt.Errorf("database handle is nil")
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	result := db.Model(&ChannelProbeObservation{}).
		Where("state = ? AND started_at <= ?", ChannelProbeObservationPending, now-channelProbeStaleAfterSeconds).
		Updates(map[string]any{
			"state":        ChannelProbeObservationMissed,
			"message":      "探测任务超时或进程中断",
			"completed_at": now,
		})
	return result.RowsAffected, result.Error
}

func CompleteChannelProbeBucket(db *gorm.DB, channelID string, bucketStart int64, state string, message string, completedAt int64) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if completedAt <= 0 {
		completedAt = time.Now().Unix()
	}
	switch strings.TrimSpace(state) {
	case ChannelProbeObservationSuccess, ChannelProbeObservationFailure, ChannelProbeObservationSkipped, ChannelProbeObservationMissed:
	default:
		return fmt.Errorf("invalid channel probe state %q", state)
	}
	return db.Model(&ChannelProbeObservation{}).
		Where("channel_id = ? AND bucket_start = ? AND state = ?", strings.TrimSpace(channelID), bucketStart, ChannelProbeObservationPending).
		Updates(map[string]any{"state": state, "message": strings.TrimSpace(message), "completed_at": completedAt}).Error
}

// Dropping an observation also discards its baseline if the model is later republished.
func PruneUnpublishedChannelAvailability(db *gorm.DB) error {
	return db.Where("channel_id NOT LIKE ?", PersonalChannelIDPrefix+"%").
		Where("NOT EXISTS (?)", db.Model(&ChannelModel{}).Select("1").
			Where("channel_models.channel_id = channel_model_availability.channel_id AND channel_models.model = channel_model_availability.model").
			Where("selected = ? AND publish_enabled = ?", true, true)).
		Delete(&ChannelModelAvailability{}).Error
}

func prunePersonalModelAvailability(tx *gorm.DB, channelID string, names []string) error {
	q := tx.Where("channel_id = ?", channelID)
	if len(names) > 0 {
		q = q.Where("model NOT IN ?", names)
	}
	return q.Delete(&ChannelModelAvailability{}).Error
}
