package redemption

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/helper"
	"github.com/yeying-community/router/common/random"
	"github.com/yeying-community/router/internal/admin/model"
)

func hydrateRedemptionGroupNamesWithDB(db *gorm.DB, rows []*model.Redemption) error {
	if db == nil || len(rows) == 0 {
		return nil
	}
	groupIDs := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		groupID := strings.TrimSpace(row.GroupID)
		if groupID == "" {
			continue
		}
		if _, ok := seen[groupID]; ok {
			continue
		}
		seen[groupID] = struct{}{}
		groupIDs = append(groupIDs, groupID)
	}
	if len(groupIDs) == 0 {
		return nil
	}
	groups := make([]model.GroupCatalog, 0, len(groupIDs))
	if err := db.Select("id", "name").Where("id IN ?", groupIDs).Find(&groups).Error; err != nil {
		return err
	}
	nameByID := make(map[string]string, len(groups))
	for _, group := range groups {
		groupID := strings.TrimSpace(group.Id)
		if groupID == "" {
			continue
		}
		nameByID[groupID] = strings.TrimSpace(group.Name)
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		row.GroupName = nameByID[strings.TrimSpace(row.GroupID)]
	}
	return nil
}

func init() {
	model.BindRedemptionRepository(model.RedemptionRepository{
		GetAllRedemptions:               GetAll,
		GetAllRedemptionsFiltered:       GetAllFiltered,
		CountRedemptionsFiltered:        CountFiltered,
		SearchRedemptions:               Search,
		GetRedemptionById:               GetByID,
		ListRedemptionsByRedeemedUserID: ListByRedeemedUserID,
		Redeem:                          Redeem,
		Insert:                          Create,
		Archive:                         Archive,
		Update:                          Update,
		Delete:                          Delete,
		DeleteRedemptionById:            DeleteByID,
	})
}

func GetAll(startIdx int, num int) ([]*model.Redemption, error) {
	return GetAllFiltered(startIdx, num, 0)
}

// GetAllFiltered 列出兑换码,可选按状态过滤。statusFilter 传 0 表示不过滤。
func GetAllFiltered(startIdx int, num int, statusFilter int) ([]*model.Redemption, error) {
	var redemptions []*model.Redemption
	query := model.DB.Where("archived_at = 0").Order("created_time desc, id desc").Limit(num).Offset(startIdx)
	if statusFilter != 0 {
		query = query.Where("status = ?", statusFilter)
	}
	err := query.Find(&redemptions).Error
	if err != nil {
		return nil, err
	}
	if err := hydrateRedemptionGroupNamesWithDB(model.DB, redemptions); err != nil {
		return nil, err
	}
	return redemptions, err
}

// CountFiltered 统计兑换码总数,过滤条件与 GetAllFiltered 保持一致。
func CountFiltered(statusFilter int) (int64, error) {
	query := model.DB.Model(&model.Redemption{}).Where("archived_at = 0")
	if statusFilter != 0 {
		query = query.Where("status = ?", statusFilter)
	}
	var total int64
	err := query.Count(&total).Error
	return total, err
}

func Search(keyword string) ([]*model.Redemption, error) {
	var redemptions []*model.Redemption
	trimmed := strings.TrimSpace(keyword)
	if trimmed == "" {
		return redemptions, nil
	}
	err := model.DB.
		Where("archived_at = 0 AND (code LIKE ? OR name LIKE ?)", trimmed+"%", trimmed+"%").
		Order("created_time desc, id desc").
		Find(&redemptions).Error
	if err != nil {
		return nil, err
	}
	if err := hydrateRedemptionGroupNamesWithDB(model.DB, redemptions); err != nil {
		return nil, err
	}
	return redemptions, err
}

func GetByID(id string) (*model.Redemption, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("id 为空！")
	}
	redemption := model.Redemption{Id: id}
	err := model.DB.First(&redemption, "id = ?", id).Error
	if err == nil && strings.TrimSpace(redemption.RedeemedByUserId) != "" {
		redemption.RedeemedByUsername = model.GetUsernameById(redemption.RedeemedByUserId)
	}
	if err == nil {
		_ = hydrateRedemptionGroupNamesWithDB(model.DB, []*model.Redemption{&redemption})
	}
	return &redemption, err
}

func ListByRedeemedUserID(userID string, limit int) ([]*model.Redemption, error) {
	normalizedUserID := strings.TrimSpace(userID)
	if normalizedUserID == "" {
		return []*model.Redemption{}, nil
	}
	if limit <= 0 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}
	rows := make([]*model.Redemption, 0, limit)
	err := model.DB.
		Where("redeemed_by_user_id = ? AND redeemed_time > 0", normalizedUserID).
		Order("redeemed_time desc, id desc").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	if err := hydrateRedemptionGroupNamesWithDB(model.DB, rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		row.RedeemedByUsername = model.GetUsernameById(normalizedUserID)
	}
	return rows, nil
}

func Redeem(ctx context.Context, code string, userId string) (model.RedemptionResult, error) {
	if code == "" {
		return model.RedemptionResult{}, errors.New("未提供兑换码")
	}
	if strings.TrimSpace(userId) == "" {
		return model.RedemptionResult{}, errors.New("无效的 user id")
	}
	redemption := &model.Redemption{}
	user := &model.User{}
	result := model.RedemptionResult{}
	codeCol := `"code"`

	err := model.DB.Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(codeCol+" = ?", code).First(redemption).Error
		if err != nil {
			return errors.New("无效的兑换码")
		}
		if redemption.Status != model.RedemptionCodeStatusEnabled {
			return errors.New("该兑换码已被使用")
		}
		if strings.TrimSpace(redemption.EntitlementProductID) == "" || redemption.ProductKind != model.EntitlementProductKindBalance {
			return errors.New("兑换码未绑定有效的充值权益")
		}
		now := helper.GetTimestamp()
		if redemption.CodeExpiresAt > 0 && now > redemption.CodeExpiresAt {
			return errors.New("该兑换码已过期")
		}
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userId).First(user).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errors.New("用户不存在")
			}
			return err
		}
		resolvedGroupID := strings.TrimSpace(redemption.GroupIDSnapshot)
		if original := strings.TrimSpace(redemption.GroupID); original != "" && original != resolvedGroupID {
			return errors.New("兑换码分组与发行快照不一致")
		}
		groupRow, err := model.ResolveEnabledCreditGroupWithDB(tx, resolvedGroupID)
		if err != nil {
			return err
		}
		redemption.GroupID = strings.TrimSpace(groupRow.Id)
		redemption.GroupName = strings.TrimSpace(groupRow.Name)
		quotaSnapshot := redemption.QuotaAmountSnapshot
		if strings.EqualFold(strings.TrimSpace(redemption.QuotaCurrencySnapshot), model.BillingCurrencyCodeYYC) {
			quotaSnapshot, err = model.ConvertYYCDecimalAmount(quotaSnapshot, redemption.YYCVersion, model.YYCLedgerCurrentVersion)
			if err != nil {
				return err
			}
		}
		quotaAmount, err := model.RedemptionQuotaAmountInt64(quotaSnapshot)
		if err != nil {
			return err
		}
		if quotaAmount <= 0 {
			return errors.New("兑换额度必须大于 0")
		}
		beforeBalanceAmount, err := model.GetEffectiveUserBalanceAmountWithDB(tx, userId, now)
		if err != nil {
			return err
		}
		redeemedAt := now
		creditExpiresAt := model.ResolveBalanceCreditExpiresAt(redeemedAt, redemption.ValidityDaysSnapshot)
		_, creditedNow, err := model.CreditUserBalanceLotWithDB(tx, model.UserBalanceLotCreditInput{
			UserID:      strings.TrimSpace(userId),
			GroupID:     resolvedGroupID,
			SourceType:  model.UserBalanceLotSourceRedeem,
			SourceID:    strings.TrimSpace(redemption.Id),
			TotalAmount: quotaAmount,
			GrantedAt:   redeemedAt,
			ExpiresAt:   creditExpiresAt,
		})
		if err != nil {
			return err
		}
		quotaIncrement := int64(0)
		if creditedNow {
			quotaIncrement = quotaAmount
		}
		if quotaIncrement > 0 && beforeBalanceAmount > math.MaxInt64-quotaIncrement {
			return errors.New("兑换后余额超出账本范围")
		}
		afterBalanceAmount := beforeBalanceAmount + quotaIncrement
		if err := tx.Model(&model.User{}).Where("id = ?", userId).Update("group", resolvedGroupID).Error; err != nil {
			return err
		}
		redemption.RedeemedTime = redeemedAt
		redemption.CreditExpiresAt = creditExpiresAt
		redemption.Status = model.RedemptionCodeStatusUsed
		redemption.RedeemedByUserId = strings.TrimSpace(userId)
		if err := tx.Save(redemption).Error; err != nil {
			return err
		}
		result = model.RedemptionResult{
			RedeemedAmount:      quotaAmount,
			BeforeBalanceAmount: beforeBalanceAmount,
			AfterBalanceAmount:  afterBalanceAmount,
			RedemptionID:        strings.TrimSpace(redemption.Id),
			RedemptionName:      strings.TrimSpace(redemption.Name),
			GroupID:             strings.TrimSpace(redemption.GroupID),
			GroupName:           strings.TrimSpace(redemption.GroupName),
			RedeemedAt:          redemption.RedeemedTime,
			CreditExpiresAt:     redemption.CreditExpiresAt,
		}
		return nil
	})
	if err != nil {
		return model.RedemptionResult{}, errors.New("兑换失败，" + err.Error())
	}
	model.RefreshUserGroupCaches(userId)
	logContent := fmt.Sprintf("通过兑换码充值 %s", common.LogQuota(result.RedeemedAmount))
	if redemptionName := strings.TrimSpace(redemption.Name); redemptionName != "" {
		logContent = fmt.Sprintf("通过兑换码充值（%s）%s", redemptionName, common.LogQuota(result.RedeemedAmount))
	}
	model.RecordTopupLog(ctx, userId, logContent, result.RedeemedAmount)
	return result, nil
}

func Create(redemption *model.Redemption) error {
	if redemption == nil {
		return errors.New("兑换码不能为空")
	}
	if strings.TrimSpace(redemption.Id) == "" {
		redemption.Id = random.GetUUID()
	}
	if redemption.CreatedTime <= 0 {
		redemption.CreatedTime = helper.GetTimestamp()
	}
	if redemption.CodeValidityDays < 0 {
		redemption.CodeValidityDays = 0
	} else if redemption.CodeValidityDays > model.UserBalanceLotMaxValidityDay {
		redemption.CodeValidityDays = model.UserBalanceLotMaxValidityDay
	}
	if redemption.CodeValidityDays > 0 {
		redemption.CodeExpiresAt = model.ResolveBalanceCreditExpiresAt(redemption.CreatedTime, redemption.CodeValidityDays)
	} else {
		redemption.CodeExpiresAt = 0
	}
	return model.DB.Create(redemption).Error
}

// Test the stored status in the write itself so a concurrent redemption wins
// over stale administrator actions. Only Redeem may transition to used.
func unusedCode(id string) *gorm.DB {
	return model.DB.Model(&model.Redemption{}).Where("id = ? AND status IN ? AND archived_at = 0 AND COALESCE(redeemed_time, 0) = 0",
		strings.TrimSpace(id), []int{model.RedemptionCodeStatusEnabled, model.RedemptionCodeStatusDisabled})
}

func checkUnusedMutation(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("兑换码不存在或已核销，已核销记录只可归档")
	}
	return nil
}

func Update(redemption *model.Redemption) error {
	if redemption.Status != model.RedemptionCodeStatusEnabled && redemption.Status != model.RedemptionCodeStatusDisabled {
		return errors.New("仅可启用或停用未核销的兑换码")
	}
	return checkUnusedMutation(unusedCode(redemption.Id).Select("name", "status").Updates(redemption))
}

func Delete(redemption *model.Redemption) error {
	return DeleteByID(redemption.Id)
}

func DeleteByID(id string) error {
	return checkUnusedMutation(unusedCode(id).Delete(&model.Redemption{}))
}

func Archive(id string) error {
	result := model.DB.Model(&model.Redemption{}).Where("id = ? AND status = ?", strings.TrimSpace(id), model.RedemptionCodeStatusUsed).
		UpdateColumn("archived_at", gorm.Expr("CASE WHEN archived_at = 0 THEN ? ELSE archived_at END", helper.GetTimestamp()))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("仅可归档已核销的兑换码")
	}
	return nil
}
