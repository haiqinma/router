package model

import (
	"errors"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Platform group IDs are UUIDs. This owner-relative reference never resolves
// through the shared group catalog, including when it appears in a token order.
const PersonalDefaultGroupID = "personal_default"
const RoutePolicyGroupOrder = "group_order"

type PersonalDefaultGroup struct {
	UserID string `gorm:"type:char(36);primaryKey"`
}

func migratePersonalDefaultGroups(db *gorm.DB) error {
	if err := db.AutoMigrate(&PersonalDefaultGroup{}); err != nil {
		return err
	}
	return db.Exec("INSERT INTO personal_default_groups (user_id) SELECT DISTINCT user_id FROM personal_channels WHERE status = ? AND user_id <> '' ON CONFLICT (user_id) DO NOTHING", PersonalChannelStatusEnabled).Error
}

func PersonalDefaultGroupEnabled(userID string) (bool, error) {
	var count int64
	err := DB.Model(&PersonalDefaultGroup{}).Where("user_id = ?", userID).Count(&count).Error
	return count > 0, err
}

func SetPersonalDefaultGroupEnabled(userID string, enabled bool) error {
	if strings.TrimSpace(userID) == "" {
		return errors.New("用户标识为空")
	}
	row := PersonalDefaultGroup{UserID: userID}
	if enabled {
		return DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	}
	return DB.Delete(&row).Error
}

func routablePersonalChannels(db *gorm.DB) *gorm.DB {
	return db.Model(&PersonalChannel{}).Where("status = ?", PersonalChannelStatusEnabled).
		Where("user_id IN (?)", db.Model(&PersonalDefaultGroup{}).Select("user_id"))
}

func ListRoutablePersonalChannels(userID string) ([]PersonalChannel, error) {
	return listPersonalChannels(routablePersonalChannels(DB).Where("user_id = ?", userID))
}

func ListPersonalChannelsForProbes() ([]PersonalChannel, error) {
	return listPersonalChannels(routablePersonalChannels(DB))
}

func TokenAllowsPersonalGroup(policy string, order []string) bool {
	switch policy {
	case PersonalRoutePolicyCommunityOnly:
		return false
	case RoutePolicyGroupOrder:
		return slices.Contains(order, PersonalDefaultGroupID)
	default:
		return true
	}
}
