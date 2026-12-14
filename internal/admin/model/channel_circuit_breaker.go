package model

import (
	"fmt"
	"strings"
	"time"

	"github.com/yeying-community/router/common/helper"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ChannelCircuitBreakerStateOpen      = "open"
	ChannelCircuitBreakerStateHalfOpen  = "half_open"
	ChannelCircuitBreakerStateRecovered = "recovered"
	ChannelCircuitBreakerStateCanceled  = "canceled"

	ChannelCircuitBreakerReasonInsufficientBalance     = "insufficient balance"
	ChannelCircuitBreakerReasonCodeInsufficientBalance = "insufficient_balance"
)

type ChannelCircuitBreakerState struct {
	ChannelId            string  `json:"channel_id" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	State                string  `json:"state" gorm:"type:varchar(32);not null;default:'open';index"`
	Reason               string  `json:"reason" gorm:"type:text"`
	ReasonCode           string  `json:"reason_code" gorm:"type:varchar(64);default:'';index"`
	SuccessRate          float64 `json:"success_rate" gorm:"type:double precision;default:0"`
	DisabledAt           int64   `json:"disabled_at" gorm:"bigint;index"`
	RecoverAfter         int64   `json:"recover_after" gorm:"bigint;index"`
	RecoveredAt          int64   `json:"recovered_at" gorm:"bigint;index"`
	UpdatedAt            int64   `json:"updated_at" gorm:"bigint;index"`
	FailureModel         string  `json:"failure_model" gorm:"type:varchar(255);default:''"`
	FailureUpstreamModel string  `json:"failure_upstream_model" gorm:"type:varchar(255);default:''"`
	FailureEndpoint      string  `json:"failure_endpoint" gorm:"type:varchar(255);default:''"`
	FailureAt            int64   `json:"failure_at" gorm:"bigint;index"`
	LastProbeAt          int64   `json:"last_probe_at" gorm:"bigint;index"`
	NextProbeAt          int64   `json:"next_probe_at" gorm:"bigint;index"`
	LastProbeResult      string  `json:"last_probe_result" gorm:"type:varchar(32);default:''"`
}

type ChannelCircuitBreakerEvent struct {
	ID                   uint    `json:"id" gorm:"primaryKey"`
	ChannelId            string  `json:"channel_id" gorm:"type:varchar(64);not null;index"`
	Event                string  `json:"event" gorm:"type:varchar(32);not null;index"`
	State                string  `json:"state" gorm:"type:varchar(32);not null;default:'';index"`
	Reason               string  `json:"reason" gorm:"type:text"`
	ReasonCode           string  `json:"reason_code" gorm:"type:varchar(64);default:'';index"`
	SuccessRate          float64 `json:"success_rate" gorm:"type:double precision;default:0"`
	RecoverAfter         int64   `json:"recover_after" gorm:"bigint;index"`
	CreatedAt            int64   `json:"created_at" gorm:"bigint;index"`
	FailureModel         string  `json:"failure_model" gorm:"type:varchar(255);default:''"`
	FailureUpstreamModel string  `json:"failure_upstream_model" gorm:"type:varchar(255);default:''"`
	FailureEndpoint      string  `json:"failure_endpoint" gorm:"type:varchar(255);default:''"`
	FailureAt            int64   `json:"failure_at" gorm:"bigint;index"`
	LastProbeResult      string  `json:"last_probe_result" gorm:"type:varchar(32);default:''"`
}

func (ChannelCircuitBreakerState) TableName() string {
	return "channel_circuit_breaker_states"
}

func (ChannelCircuitBreakerEvent) TableName() string {
	return "channel_circuit_breaker_events"
}

func RecordInsufficientBalanceChannelCircuitBreakerRecovered(channelID string) error {
	return recordInsufficientBalanceChannelCircuitBreakerRecoveredWithDB(DB, channelID)
}

func RestoreInsufficientBalanceChannelIfAutoDisabled(channelID string) (bool, error) {
	return restoreInsufficientBalanceChannelIfAutoDisabledWithDB(DB, channelID)
}

func RecordChannelCircuitBreakerCanceled(channelID string, reason string) error {
	return updateChannelCircuitBreakerStateWithDB(DB, channelID, ChannelCircuitBreakerStateCanceled, reason)
}

func RecordInsufficientBalanceChannelCircuitBreaker(channelID string, modelName string, upstreamModel string, endpoint string, reason string) error {
	return recordInsufficientBalanceChannelCircuitBreakerWithDB(DB, channelID, modelName, upstreamModel, endpoint, reason)
}

func DisableInsufficientBalanceChannel(channelID string, modelName string, upstreamModel string, endpoint string, reason string) (bool, error) {
	disabled, err := disableInsufficientBalanceChannelWithDB(DB, channelID, modelName, upstreamModel, endpoint, reason)
	if err != nil || !disabled {
		return disabled, err
	}
	channel, err := GetChannelById(strings.TrimSpace(channelID))
	if err != nil {
		return true, err
	}
	if err := channel.UpdateGroupModelChannels(); err != nil {
		return true, err
	}
	return true, nil
}

func RecordInsufficientBalanceProbeResult(channelID string, result string) error {
	return recordInsufficientBalanceProbeResultWithDB(DB, channelID, result)
}

func IsInsufficientBalanceCircuitBreakerState(row ChannelCircuitBreakerState) bool {
	if strings.TrimSpace(strings.ToLower(row.State)) != ChannelCircuitBreakerStateCanceled {
		return false
	}
	return strings.TrimSpace(strings.ToLower(row.ReasonCode)) == ChannelCircuitBreakerReasonCodeInsufficientBalance ||
		strings.TrimSpace(strings.ToLower(row.Reason)) == ChannelCircuitBreakerReasonInsufficientBalance
}

func GetChannelCircuitBreakerState(channelID string) (ChannelCircuitBreakerState, error) {
	return getChannelCircuitBreakerStateWithDB(DB, channelID)
}

func ListChannelCircuitBreakerStatesByChannelIDsWithDB(db *gorm.DB, channelIDs []string) ([]ChannelCircuitBreakerState, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedIDs := make([]string, 0, len(channelIDs))
	seen := make(map[string]struct{}, len(channelIDs))
	for _, channelID := range channelIDs {
		normalizedID := strings.TrimSpace(channelID)
		if normalizedID == "" {
			continue
		}
		if _, ok := seen[normalizedID]; ok {
			continue
		}
		seen[normalizedID] = struct{}{}
		normalizedIDs = append(normalizedIDs, normalizedID)
	}
	if len(normalizedIDs) == 0 {
		return []ChannelCircuitBreakerState{}, nil
	}
	rows := make([]ChannelCircuitBreakerState, 0, len(normalizedIDs))
	err := db.Where("channel_id IN ?", normalizedIDs).Find(&rows).Error
	return rows, err
}

func ListChannelCircuitBreakerEventsWithDB(db *gorm.DB, channelID string, limit int) ([]ChannelCircuitBreakerEvent, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return nil, fmt.Errorf("channel id is empty")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows := make([]ChannelCircuitBreakerEvent, 0, limit)
	err := db.Where("channel_id = ?", normalizedChannelID).
		Order("created_at desc, id desc").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func ListRecentChannelCircuitBreakerEventsWithDB(db *gorm.DB, limit int) ([]ChannelCircuitBreakerEvent, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows := make([]ChannelCircuitBreakerEvent, 0, limit)
	err := db.Order("created_at desc, id desc").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func recordChannelCircuitBreakerOpenWithDB(db *gorm.DB, channelID string, reason string, successRate float64, recoverAfter int64) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return nil
	}
	now := helper.GetTimestamp()
	row := ChannelCircuitBreakerState{
		ChannelId:    normalizedChannelID,
		State:        ChannelCircuitBreakerStateOpen,
		Reason:       strings.TrimSpace(reason),
		SuccessRate:  successRate,
		DisabledAt:   now,
		RecoverAfter: recoverAfter,
		RecoveredAt:  0,
		UpdatedAt:    now,
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return createChannelCircuitBreakerEventWithDB(tx, ChannelCircuitBreakerEvent{
			ChannelId:    normalizedChannelID,
			Event:        ChannelCircuitBreakerStateOpen,
			State:        ChannelCircuitBreakerStateOpen,
			Reason:       row.Reason,
			SuccessRate:  successRate,
			RecoverAfter: recoverAfter,
			CreatedAt:    now,
		})
	})
}

func updateChannelCircuitBreakerStateWithDB(db *gorm.DB, channelID string, state string, reason string) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedState := strings.TrimSpace(state)
	if normalizedChannelID == "" || normalizedState == "" {
		return nil
	}
	now := helper.GetTimestamp()
	if normalizedState == ChannelCircuitBreakerStateCanceled {
		normalizedReason := strings.TrimSpace(reason)
		row := ChannelCircuitBreakerState{
			ChannelId:   normalizedChannelID,
			State:       normalizedState,
			Reason:      normalizedReason,
			DisabledAt:  now,
			RecoveredAt: 0,
			UpdatedAt:   now,
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(&row).Error; err != nil {
				return err
			}
			return createChannelCircuitBreakerEventWithDB(tx, ChannelCircuitBreakerEvent{
				ChannelId: normalizedChannelID,
				Event:     normalizedState,
				State:     normalizedState,
				Reason:    normalizedReason,
				CreatedAt: now,
			})
		})
	}
	updates := map[string]any{
		"state":      normalizedState,
		"updated_at": now,
	}
	if normalizedState == ChannelCircuitBreakerStateRecovered {
		updates["recovered_at"] = now
	}
	if normalizedReason := strings.TrimSpace(reason); normalizedReason != "" {
		updates["reason"] = normalizedReason
	}
	return db.Transaction(func(tx *gorm.DB) error {
		updateResult := tx.Model(&ChannelCircuitBreakerState{}).
			Where("channel_id = ? AND state IN ?", normalizedChannelID, []string{ChannelCircuitBreakerStateOpen, ChannelCircuitBreakerStateHalfOpen}).
			Updates(updates)
		if updateResult.Error != nil {
			return updateResult.Error
		}
		if updateResult.RowsAffected == 0 {
			return nil
		}
		return createChannelCircuitBreakerEventWithDB(tx, ChannelCircuitBreakerEvent{
			ChannelId: normalizedChannelID,
			Event:     normalizedState,
			State:     normalizedState,
			Reason:    strings.TrimSpace(reason),
			CreatedAt: now,
		})
	})
}

func recordInsufficientBalanceChannelCircuitBreakerWithDB(db *gorm.DB, channelID string, modelName string, upstreamModel string, endpoint string, reason string) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return nil
	}
	now := helper.GetTimestamp()
	row := ChannelCircuitBreakerState{
		ChannelId:            normalizedChannelID,
		State:                ChannelCircuitBreakerStateCanceled,
		Reason:               strings.TrimSpace(reason),
		ReasonCode:           ChannelCircuitBreakerReasonCodeInsufficientBalance,
		DisabledAt:           now,
		FailureModel:         strings.TrimSpace(modelName),
		FailureUpstreamModel: strings.TrimSpace(upstreamModel),
		FailureEndpoint:      strings.TrimSpace(endpoint),
		FailureAt:            now,
		LastProbeResult:      "",
		UpdatedAt:            now,
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return createChannelCircuitBreakerEventWithDB(tx, ChannelCircuitBreakerEvent{
			ChannelId:            normalizedChannelID,
			Event:                ChannelCircuitBreakerStateCanceled,
			State:                ChannelCircuitBreakerStateCanceled,
			Reason:               row.Reason,
			ReasonCode:           row.ReasonCode,
			FailureModel:         row.FailureModel,
			FailureUpstreamModel: row.FailureUpstreamModel,
			FailureEndpoint:      row.FailureEndpoint,
			FailureAt:            row.FailureAt,
			CreatedAt:            now,
		})
	})
}

func disableInsufficientBalanceChannelWithDB(db *gorm.DB, channelID string, modelName string, upstreamModel string, endpoint string, reason string) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return false, nil
	}
	now := helper.GetTimestamp()
	disabled := false
	row := ChannelCircuitBreakerState{
		ChannelId:            normalizedChannelID,
		State:                ChannelCircuitBreakerStateCanceled,
		Reason:               strings.TrimSpace(reason),
		ReasonCode:           ChannelCircuitBreakerReasonCodeInsufficientBalance,
		DisabledAt:           now,
		FailureModel:         strings.TrimSpace(modelName),
		FailureUpstreamModel: strings.TrimSpace(upstreamModel),
		FailureEndpoint:      strings.TrimSpace(endpoint),
		FailureAt:            now,
		UpdatedAt:            now,
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		channelUpdate := tx.Model(&PlatformChannel{}).
			Where("id = ? AND status IN ?", normalizedChannelID, []int{ChannelStatusEnabled, ChannelStatusHalfOpen, ChannelStatusAutoDisabled}).
			Updates(map[string]any{"status": ChannelStatusAutoDisabled, "updated_at": now})
		if channelUpdate.Error != nil {
			return channelUpdate.Error
		}
		if channelUpdate.RowsAffected == 0 {
			return nil
		}
		disabled = true
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return createChannelCircuitBreakerEventWithDB(tx, ChannelCircuitBreakerEvent{
			ChannelId:            normalizedChannelID,
			Event:                ChannelCircuitBreakerStateCanceled,
			State:                ChannelCircuitBreakerStateCanceled,
			Reason:               row.Reason,
			ReasonCode:           row.ReasonCode,
			FailureModel:         row.FailureModel,
			FailureUpstreamModel: row.FailureUpstreamModel,
			FailureEndpoint:      row.FailureEndpoint,
			FailureAt:            row.FailureAt,
			CreatedAt:            now,
		})
	}); err != nil {
		return false, err
	}
	return disabled, nil
}

func recordInsufficientBalanceProbeResultWithDB(db *gorm.DB, channelID string, result string) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return nil
	}
	normalizedResult := strings.TrimSpace(strings.ToLower(result))
	if normalizedResult == "" {
		normalizedResult = "failed"
	}
	now := helper.GetTimestamp()
	nextProbeAt := now + int64((10 * time.Minute).Seconds())
	return db.Model(&ChannelCircuitBreakerState{}).
		Where("channel_id = ? AND state = ? AND (reason_code = ? OR LOWER(TRIM(reason)) = ?)", normalizedChannelID, ChannelCircuitBreakerStateCanceled, ChannelCircuitBreakerReasonCodeInsufficientBalance, ChannelCircuitBreakerReasonInsufficientBalance).
		Updates(map[string]any{
			"last_probe_at":     now,
			"next_probe_at":     nextProbeAt,
			"last_probe_result": normalizedResult,
			"updated_at":        now,
		}).Error
}

func recordInsufficientBalanceChannelCircuitBreakerRecoveredWithDB(db *gorm.DB, channelID string) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return nil
	}
	now := helper.GetTimestamp()
	updates := map[string]any{
		"state":             ChannelCircuitBreakerStateRecovered,
		"recovered_at":      now,
		"updated_at":        now,
		"last_probe_at":     now,
		"last_probe_result": "success",
	}
	return db.Transaction(func(tx *gorm.DB) error {
		updateResult := tx.Model(&ChannelCircuitBreakerState{}).
			Where("channel_id = ? AND state = ? AND (reason_code = ? OR LOWER(TRIM(reason)) = ?)", normalizedChannelID, ChannelCircuitBreakerStateCanceled, ChannelCircuitBreakerReasonCodeInsufficientBalance, ChannelCircuitBreakerReasonInsufficientBalance).
			Updates(updates)
		if updateResult.Error != nil {
			return updateResult.Error
		}
		if updateResult.RowsAffected == 0 {
			return nil
		}
		return createChannelCircuitBreakerEventWithDB(tx, ChannelCircuitBreakerEvent{
			ChannelId:  normalizedChannelID,
			Event:      ChannelCircuitBreakerStateRecovered,
			State:      ChannelCircuitBreakerStateRecovered,
			Reason:     ChannelCircuitBreakerReasonInsufficientBalance,
			ReasonCode: ChannelCircuitBreakerReasonCodeInsufficientBalance,
			CreatedAt:  now,
		})
	})
}

func restoreInsufficientBalanceChannelIfAutoDisabledWithDB(db *gorm.DB, channelID string) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return false, nil
	}
	now := helper.GetTimestamp()
	restored := false
	err := db.Transaction(func(tx *gorm.DB) error {
		channelUpdate := tx.Model(&PlatformChannel{}).
			Where("id = ? AND status = ?", normalizedChannelID, ChannelStatusAutoDisabled).
			Updates(map[string]any{"status": ChannelStatusEnabled, "updated_at": now})
		if channelUpdate.Error != nil {
			return channelUpdate.Error
		}
		if channelUpdate.RowsAffected == 0 {
			return nil
		}
		stateUpdate := tx.Model(&ChannelCircuitBreakerState{}).
			Where("channel_id = ? AND state = ? AND (reason_code = ? OR LOWER(TRIM(reason)) = ?)", normalizedChannelID, ChannelCircuitBreakerStateCanceled, ChannelCircuitBreakerReasonCodeInsufficientBalance, ChannelCircuitBreakerReasonInsufficientBalance).
			Updates(map[string]any{
				"state":             ChannelCircuitBreakerStateRecovered,
				"recovered_at":      now,
				"updated_at":        now,
				"last_probe_at":     now,
				"last_probe_result": "success",
			})
		if stateUpdate.Error != nil {
			return stateUpdate.Error
		}
		if stateUpdate.RowsAffected == 0 {
			return fmt.Errorf("channel %s has no active insufficient-balance state", normalizedChannelID)
		}
		if err := createChannelCircuitBreakerEventWithDB(tx, ChannelCircuitBreakerEvent{
			ChannelId:  normalizedChannelID,
			Event:      ChannelCircuitBreakerStateRecovered,
			State:      ChannelCircuitBreakerStateRecovered,
			Reason:     ChannelCircuitBreakerReasonInsufficientBalance,
			ReasonCode: ChannelCircuitBreakerReasonCodeInsufficientBalance,
			CreatedAt:  now,
		}); err != nil {
			return err
		}
		restored = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if restored {
		InvalidateChannelCache()
	}
	return restored, nil
}

func createChannelCircuitBreakerEventWithDB(db *gorm.DB, event ChannelCircuitBreakerEvent) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	event.ChannelId = strings.TrimSpace(event.ChannelId)
	event.Event = strings.TrimSpace(event.Event)
	event.State = strings.TrimSpace(event.State)
	event.Reason = strings.TrimSpace(event.Reason)
	if event.ChannelId == "" || event.Event == "" {
		return nil
	}
	if event.CreatedAt <= 0 {
		event.CreatedAt = helper.GetTimestamp()
	}
	return db.Create(&event).Error
}

func getChannelCircuitBreakerStateWithDB(db *gorm.DB, channelID string) (ChannelCircuitBreakerState, error) {
	if db == nil {
		return ChannelCircuitBreakerState{}, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return ChannelCircuitBreakerState{}, fmt.Errorf("channel id is empty")
	}
	row := ChannelCircuitBreakerState{}
	err := db.First(&row, "channel_id = ?", normalizedChannelID).Error
	return row, err
}

// TransitionMetricCircuit serializes channel and breaker changes in the same
// lock order as insufficient-balance handling. A stale sample changes no rows.
func TransitionMetricCircuit(db *gorm.DB, channelID string, from, to int, rate float64, delaySeconds int) (*PlatformChannel, error) {
	var changed *PlatformChannel
	err := db.Transaction(func(tx *gorm.DB) error {
		var row PlatformChannel
		locked := tx.Select("id", "name").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ?", channelID, from).Limit(1).Find(&row)
		if locked.Error != nil || locked.RowsAffected == 0 {
			return locked.Error
		}
		query := tx.Model(&row)
		switch {
		case from == ChannelStatusEnabled && to == ChannelStatusAutoDisabled:
		case from == ChannelStatusHalfOpen && (to == ChannelStatusEnabled || to == ChannelStatusAutoDisabled):
			query = query.Where("EXISTS (SELECT 1 FROM channel_circuit_breaker_states WHERE channel_id = ? AND state = ? AND reason = ?)", channelID, ChannelCircuitBreakerStateHalfOpen, "low_success_rate")
		case from == ChannelStatusAutoDisabled && to == ChannelStatusHalfOpen:
			query = query.Where("EXISTS (SELECT 1 FROM channel_circuit_breaker_states WHERE channel_id = ? AND state = ? AND reason = ? AND recover_after <= "+databaseUnixTime(tx)+")", channelID, ChannelCircuitBreakerStateOpen, "low_success_rate")
		default:
			return fmt.Errorf("invalid metric channel transition %d to %d", from, to)
		}
		update := query.Updates(map[string]any{"status": to, "updated_at": gorm.Expr(databaseUnixTime(tx))})
		if update.Error != nil || update.RowsAffected == 0 {
			return update.Error
		}
		changed = &row
		switch to {
		case ChannelStatusAutoDisabled:
			var now int64
			if err := tx.Raw("SELECT " + databaseUnixTime(tx)).Scan(&now).Error; err != nil {
				return err
			}
			return recordChannelCircuitBreakerOpenWithDB(tx, channelID, "low_success_rate", rate, now+int64(delaySeconds))
		case ChannelStatusHalfOpen:
			return updateChannelCircuitBreakerStateWithDB(tx, channelID, ChannelCircuitBreakerStateHalfOpen, "")
		default:
			return updateChannelCircuitBreakerStateWithDB(tx, channelID, ChannelCircuitBreakerStateRecovered, "")
		}
	})
	return changed, err
}

func ListDueMetricCircuitIDs(db *gorm.DB) ([]string, error) {
	var ids []string
	err := db.Model(&ChannelCircuitBreakerState{}).Joins("JOIN platform_channels AS c ON c.id = channel_id").
		Where("state = ? AND reason = ? AND c.status = ? AND recover_after <= "+databaseUnixTime(db), ChannelCircuitBreakerStateOpen, "low_success_rate", ChannelStatusAutoDisabled).
		Order("recover_after, channel_id").Limit(100).Pluck("channel_id", &ids).Error
	return ids, err
}
