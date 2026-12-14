package model

import (
	"fmt"

	"gorm.io/gorm"
)

// DeletePlatformChannelRuntimeWithDB participates in the caller's deletion
// transaction. Task history and accounting records remain available for audit.
func DeletePlatformChannelRuntimeWithDB(db *gorm.DB, channelIDs []string) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	ids := normalizeTrimmedValuesPreserveOrder(channelIDs)
	if len(ids) == 0 {
		return nil
	}
	for _, row := range []any{
		&ChannelModelEndpoint{}, &ChannelModelEndpointPolicy{},
		&ChannelModelAvailability{}, &GroupChannel{}, &GroupModelChannel{},
	} {
		if err := db.Where("channel_id IN ?", ids).Delete(row).Error; err != nil {
			return err
		}
	}
	if err := db.Model(&AsyncTask{}).
		Where("channel_id IN ? AND status = ?", ids, AsyncTaskStatusPending).
		Updates(map[string]any{
			"status": AsyncTaskStatusCanceled, "error_message": "渠道已删除，任务已取消",
			"finished_at": gorm.Expr(databaseUnixTime(db)),
		}).Error; err != nil {
		return err
	}
	return db.Model(&AsyncTask{}).
		Where("channel_id IN ? AND status = ?", ids, AsyncTaskStatusRunning).
		UpdateColumn("cancel_requested", true).Error
}

func migrateOrphanPlatformChannelEndpoints(db *gorm.DB) error {
	var ids []string
	if err := db.Model(&ChannelModelEndpoint{}).
		Where("channel_id NOT LIKE ?", "personal:%").
		Where("channel_id NOT IN (?)", db.Model(&PlatformChannel{}).Select("id")).
		Distinct().Pluck("channel_id", &ids).Error; err != nil {
		return err
	}
	return DeletePlatformChannelRuntimeWithDB(db, ids)
}

// Only runtime recovery uses these filters. The duty station also displays
// manually disabled capabilities and must retain its independent query.
func RuntimeRecoveryCandidates(db *gorm.DB) *gorm.DB {
	if db == nil {
		return nil
	}
	enabled := db.Model(&PlatformChannel{}).Select("id").Where("status = ?", ChannelStatusEnabled)
	return db.Where("disabled_by = ?", "runtime").Where("channel_id IN (?)", enabled)
}
