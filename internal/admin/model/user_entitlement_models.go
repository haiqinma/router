package model

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/yeying-community/router/common/helper"
	commonutils "github.com/yeying-community/router/common/utils"
	"gorm.io/gorm"
)

const (
	UserEntitlementSourcePackage    = "package"
	UserEntitlementSourceTopup      = "topup"
	UserEntitlementSourceRedemption = "redemption"
)

// EntitlementUnavailableError means the user cannot currently obtain a
// group-backed entitlement for the requested model. ModelUnavailable is set
// only when the model is no longer present in any enabled group, which lets
// callers distinguish a retired model from an expired package or exhausted
// balance lot.
type EntitlementUnavailableError struct {
	Model            string
	ModelUnavailable bool
}

func (e *EntitlementUnavailableError) Error() string {
	return fmt.Sprintf("当前账号对模型 %s 没有有效权益，可能是套餐已过期或额度已用尽，请充值或购买对应套餐后重试", e.Model)
}

type UserEntitlementSource struct {
	SourceType string   `json:"source_type"`
	SourceID   string   `json:"source_id,omitempty"`
	SourceName string   `json:"source_name,omitempty"`
	GroupID    string   `json:"group_id"`
	GroupName  string   `json:"group_name,omitempty"`
	Priority   int      `json:"priority"`
	Models     []string `json:"models,omitempty"`
}

type UserEntitlementModelSource struct {
	SourceType    string `json:"source_type"`
	SourceID      string `json:"source_id,omitempty"`
	SourceName    string `json:"source_name,omitempty"`
	GroupID       string `json:"group_id"`
	GroupName     string `json:"group_name,omitempty"`
	Provider      string `json:"provider,omitempty"`
	ProviderLabel string `json:"provider_label,omitempty"`
	Priority      int    `json:"priority"`
}

type UserAvailableModel struct {
	Model         string                       `json:"model"`
	Provider      string                       `json:"provider,omitempty"`
	ProviderLabel string                       `json:"provider_label,omitempty"`
	Sources       []UserEntitlementModelSource `json:"sources"`
}

type UserEntitlementModelsPayload struct {
	Models  []string                           `json:"models"`
	Items   []UserAvailableModel               `json:"items"`
	Sources []UserEntitlementSource            `json:"sources"`
	ByModel map[string][]UserEntitlementSource `json:"-"`
}

func normalizeEntitlementSource(row UserEntitlementSource) UserEntitlementSource {
	row.SourceType = strings.TrimSpace(row.SourceType)
	row.SourceID = strings.TrimSpace(row.SourceID)
	row.SourceName = strings.TrimSpace(row.SourceName)
	row.GroupID = strings.TrimSpace(row.GroupID)
	row.GroupName = strings.TrimSpace(row.GroupName)
	row.Models = NormalizeChannelModelIDsPreserveOrder(row.Models)
	return row
}

func hydrateEntitlementSourceGroupNameWithDB(db *gorm.DB, row *UserEntitlementSource) {
	if db == nil || row == nil || strings.TrimSpace(row.GroupName) != "" || strings.TrimSpace(row.GroupID) == "" {
		return
	}
	group := GroupCatalog{}
	if err := db.Select("id", "name").Where("id = ?", strings.TrimSpace(row.GroupID)).Take(&group).Error; err == nil {
		row.GroupName = strings.TrimSpace(group.Name)
	}
}

func listUserEntitlementSourcesWithDB(db *gorm.DB, userID string, now int64) ([]UserEntitlementSource, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedUserID := strings.TrimSpace(userID)
	if normalizedUserID == "" {
		return []UserEntitlementSource{}, nil
	}
	effectiveNow := now
	if effectiveNow <= 0 {
		effectiveNow = helper.GetTimestamp()
	}
	if err := syncUserPackageSubscriptionsWithDB(db, normalizedUserID, effectiveNow); err != nil {
		return nil, err
	}
	sources := make([]UserEntitlementSource, 0)
	packageRows := make([]UserPackageSubscription, 0)
	if err := db.
		Joins("JOIN groups g ON g.id = user_package_subscriptions.group_id AND g.enabled = ?", true).
		Where("user_id = ? AND status = ? AND started_at <= ? AND (expires_at = 0 OR expires_at > ?) AND COALESCE(TRIM(group_id), '') <> ''",
			normalizedUserID,
			UserPackageSubscriptionStatusActive,
			effectiveNow,
			effectiveNow,
		).
		Order("user_package_subscriptions.updated_at desc, user_package_subscriptions.started_at desc, user_package_subscriptions.id desc").
		Find(&packageRows).Error; err != nil {
		return nil, err
	}
	for _, item := range packageRows {
		sources = append(sources, normalizeEntitlementSource(UserEntitlementSource{
			SourceType: UserEntitlementSourcePackage,
			SourceID:   item.Id,
			SourceName: item.PackageName,
			GroupID:    item.GroupID,
			Priority:   10,
		}))
	}

	// Orders and codes only supply display metadata. The lot owns the grant.
	var lots []struct{ SourceID, SourceType, GroupID, GroupName, TopupPlanID, Title, Name string }
	if err := db.Table(UserBalanceLotsTableName+" AS l").
		Select("l.source_id, l.source_type, l.group_id, g.name AS group_name, o.topup_plan_id, o.title, r.name").
		Joins("JOIN groups g ON g.id = l.group_id AND g.enabled = ?", true).
		Joins("LEFT JOIN topup_orders o ON l.source_type = ? AND o.id = l.source_id AND o.user_id = l.user_id", UserBalanceLotSourceTopup).
		Joins("LEFT JOIN redemptions r ON l.source_type = ? AND r.id = l.source_id AND r.redeemed_by_user_id = l.user_id", UserBalanceLotSourceRedeem).
		Where("l.user_id = ? AND l.source_type IN ? AND TRIM(l.group_id) <> '' AND l.status = ? AND l.remaining_amount > 0 AND (l.expires_at = 0 OR l.expires_at > ?)",
			normalizedUserID, []string{UserBalanceLotSourceTopup, UserBalanceLotSourceRedeem}, UserBalanceLotStatusActive, effectiveNow).
		Order("l.granted_at desc, l.created_at desc, l.id desc").
		Scan(&lots).Error; err != nil {
		return nil, err
	}
	for _, lot := range lots {
		source := UserEntitlementSource{SourceID: lot.SourceID, GroupID: lot.GroupID, GroupName: lot.GroupName}
		if lot.SourceType == UserBalanceLotSourceTopup {
			source.SourceType, source.SourceName, source.Priority = UserEntitlementSourceTopup, lot.Title, 20
			if strings.TrimSpace(lot.TopupPlanID) != "" {
				source.SourceID = lot.TopupPlanID
			}
		} else {
			source.SourceType, source.SourceName, source.Priority = UserEntitlementSourceRedemption, lot.Name, 30
		}
		sources = append(sources, source)
	}

	seen := make(map[string]struct{}, len(sources))
	result := make([]UserEntitlementSource, 0, len(sources))
	for _, source := range sources {
		source = normalizeEntitlementSource(source)
		if source.GroupID == "" {
			continue
		}
		key := source.SourceType + "::" + source.SourceID + "::" + source.GroupID
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		hydrateEntitlementSourceGroupNameWithDB(db, &source)
		result = append(result, source)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Priority != result[j].Priority {
			return result[i].Priority < result[j].Priority
		}
		if result[i].SourceName != result[j].SourceName {
			return result[i].SourceName < result[j].SourceName
		}
		return result[i].GroupID < result[j].GroupID
	})
	return result, nil
}

func ListUserEntitlementSources(userID string) ([]UserEntitlementSource, error) {
	return listUserEntitlementSourcesWithDB(DB, userID, helper.GetTimestamp())
}

// ListUserEntitlementGroupIDsWithDB returns the enabled groups that currently
// authorize the user through an active package or an active balance lot. It
// intentionally excludes account-wide refund lots because those lots can be
// spent only within a group that another entitlement already authorizes.
func ListUserEntitlementGroupIDsWithDB(db *gorm.DB, userID string, now int64) ([]string, error) {
	sources, err := listUserEntitlementSourcesWithDB(db, userID, now)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(sources))
	groupIDs := make([]string, 0, len(sources))
	for _, source := range sources {
		groupID := strings.TrimSpace(source.GroupID)
		if groupID == "" {
			continue
		}
		if _, exists := seen[groupID]; exists {
			continue
		}
		seen[groupID] = struct{}{}
		groupIDs = append(groupIDs, groupID)
	}
	sort.Strings(groupIDs)
	return groupIDs, nil
}

func listEntitlementGroupModels(ctx context.Context, db *gorm.DB, groupID string) ([]string, error) {
	if db == DB {
		return CacheGetGroupModels(ctx, groupID)
	}
	return listGroupModelNamesWithDB(db, groupID, true)
}

func providerLabel(provider string) string {
	switch commonutils.NormalizeProvider(provider) {
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case "google":
		return "Google"
	case "deepseek":
		return "DeepSeek"
	case "qwen":
		return "QianWen"
	case "zhipu":
		return "ZhiPu"
	case "volcengine":
		return "VolcEngine"
	case "hunyuan":
		return "Hunyuan"
	case "baidu":
		return "BaiDu"
	case "xai":
		return "xAI"
	case "mistral":
		return "Mistral"
	case "cohere":
		return "Cohere"
	case "minimax":
		return "MiniMax"
	case "moonshot":
		return "Moonshot AI / Kimi"
	case "amazon-nova":
		return "Amazon Nova"
	case "meta":
		return "Meta"
	case "black-forest-labs":
		return "Black Forest Labs"
	case "perplexity":
		return "Perplexity"
	case "voyageai":
		return "Voyage AI"
	case "deepgram":
		return "Deepgram"
	case "assemblyai":
		return "AssemblyAI"
	default:
		normalized := commonutils.NormalizeProvider(provider)
		if normalized == "" || normalized == "unknown" {
			return ""
		}
		return normalized
	}
}

func listEntitlementGroupModelProviders(db *gorm.DB, groupID string, models []string) (map[string]string, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedModels := NormalizeChannelModelIDsPreserveOrder(models)
	result := make(map[string]string, len(normalizedModels))
	if strings.TrimSpace(groupID) == "" || len(normalizedModels) == 0 {
		return result, nil
	}
	if db == DB {
		groupProviders, err := ListGroupModelProviderMapByModels(groupID, normalizedModels)
		if err != nil {
			return nil, err
		}
		for modelName, provider := range groupProviders {
			result[modelName] = NormalizeGroupModelProviderValue(provider)
		}
	} else {
		rows := make([]GroupModel, 0, len(normalizedModels))
		groupCol := `"group"`
		if err := db.
			Select(groupCol, "model", "provider").
			Where(groupCol+" = ?", strings.TrimSpace(groupID)).
			Where("enabled = ?", true).
			Where("model IN ?", normalizedModels).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		groupProviders, err := buildGroupModelProviderMap(rows)
		if err != nil {
			return nil, err
		}
		for modelName, provider := range groupProviders {
			result[modelName] = NormalizeGroupModelProviderValue(provider)
		}
	}
	missingModels := make([]string, 0)
	for _, modelName := range normalizedModels {
		if NormalizeGroupModelProviderValue(result[modelName]) == "" {
			missingModels = append(missingModels, modelName)
		}
	}
	if len(missingModels) == 0 {
		return result, nil
	}
	fallbackProviders, err := LoadUniqueProviderMapByModelsWithDB(db, missingModels)
	if err != nil {
		return nil, err
	}
	for modelName, provider := range fallbackProviders {
		if NormalizeGroupModelProviderValue(result[modelName]) == "" {
			result[modelName] = NormalizeGroupModelProviderValue(provider)
		}
	}
	for _, modelName := range missingModels {
		if NormalizeGroupModelProviderValue(result[modelName]) == "" {
			resolved := commonutils.ResolveProvider(modelName)
			if resolved != "unknown" {
				result[modelName] = NormalizeGroupModelProviderValue(resolved)
			}
		}
	}
	return result, nil
}

func BuildUserEntitlementModelsWithDB(ctx context.Context, db *gorm.DB, userID string) (UserEntitlementModelsPayload, error) {
	sources, err := listUserEntitlementSourcesWithDB(db, userID, helper.GetTimestamp())
	if err != nil {
		return UserEntitlementModelsPayload{}, err
	}
	byModel := make(map[string][]UserEntitlementSource)
	providerByModel := make(map[string]string)
	providerByModelSource := make(map[string]map[string]string)
	modelSet := make(map[string]struct{})
	enrichedSources := make([]UserEntitlementSource, 0, len(sources))
	for _, source := range sources {
		models, err := listEntitlementGroupModels(ctx, db, source.GroupID)
		if err != nil {
			return UserEntitlementModelsPayload{}, err
		}
		source.Models = NormalizeChannelModelIDsPreserveOrder(models)
		providers, err := listEntitlementGroupModelProviders(db, source.GroupID, source.Models)
		if err != nil {
			return UserEntitlementModelsPayload{}, err
		}
		enrichedSources = append(enrichedSources, source)
		for _, modelName := range source.Models {
			if strings.TrimSpace(modelName) == "" {
				continue
			}
			provider := NormalizeGroupModelProviderValue(providers[modelName])
			if provider != "" && providerByModel[modelName] == "" {
				providerByModel[modelName] = provider
			}
			if provider != "" {
				if _, ok := providerByModelSource[modelName]; !ok {
					providerByModelSource[modelName] = make(map[string]string)
				}
				sourceKey := source.SourceType + "::" + source.SourceID + "::" + source.GroupID
				providerByModelSource[modelName][sourceKey] = provider
			}
			modelSet[modelName] = struct{}{}
			byModel[modelName] = append(byModel[modelName], source)
		}
	}
	models := make([]string, 0, len(modelSet))
	for modelName := range modelSet {
		models = append(models, modelName)
	}
	sort.Strings(models)
	items := make([]UserAvailableModel, 0, len(models))
	for _, modelName := range models {
		sourceItems := byModel[modelName]
		sort.SliceStable(sourceItems, func(i, j int) bool {
			if sourceItems[i].Priority != sourceItems[j].Priority {
				return sourceItems[i].Priority < sourceItems[j].Priority
			}
			if sourceItems[i].SourceName != sourceItems[j].SourceName {
				return sourceItems[i].SourceName < sourceItems[j].SourceName
			}
			return sourceItems[i].GroupID < sourceItems[j].GroupID
		})
		modelSources := make([]UserEntitlementModelSource, 0, len(sourceItems))
		for _, source := range sourceItems {
			sourceKey := source.SourceType + "::" + source.SourceID + "::" + source.GroupID
			sourceProvider := NormalizeGroupModelProviderValue(providerByModelSource[modelName][sourceKey])
			modelSources = append(modelSources, UserEntitlementModelSource{
				SourceType:    source.SourceType,
				SourceID:      source.SourceID,
				SourceName:    source.SourceName,
				GroupID:       source.GroupID,
				GroupName:     source.GroupName,
				Provider:      sourceProvider,
				ProviderLabel: providerLabel(sourceProvider),
				Priority:      source.Priority,
			})
		}
		provider := NormalizeGroupModelProviderValue(providerByModel[modelName])
		items = append(items, UserAvailableModel{
			Model:         modelName,
			Provider:      provider,
			ProviderLabel: providerLabel(provider),
			Sources:       modelSources,
		})
	}
	return UserEntitlementModelsPayload{
		Models:  models,
		Items:   items,
		Sources: enrichedSources,
		ByModel: byModel,
	}, nil
}

func BuildUserEntitlementModels(ctx context.Context, userID string) (UserEntitlementModelsPayload, error) {
	return BuildUserEntitlementModelsWithDB(ctx, DB, userID)
}

func hasEnabledGroupModelWithDB(db *gorm.DB, modelName string) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("database handle is nil")
	}
	candidates := NormalizeProviderLookupCandidates(modelName)
	if len(candidates) == 0 {
		return false, nil
	}

	var count int64
	err := db.Table(GroupModelsTableName+" AS gm").
		Joins(`JOIN groups AS g ON g.id = gm."group" AND g.enabled = ?`, true).
		Where("gm.enabled = ?", true).
		Where("gm.model IN ?", candidates).
		Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func ResolveUserEntitlementGroupForModelWithDB(ctx context.Context, db *gorm.DB, userID string, modelName string) (string, *UserEntitlementSource, error) {
	normalizedModel := strings.TrimSpace(modelName)
	if normalizedModel == "" {
		groupID, err := getUserEffectiveGroupWithDB(db, userID)
		if err != nil {
			return "", nil, err
		}
		return groupID, nil, nil
	}
	payload, err := BuildUserEntitlementModelsWithDB(ctx, db, userID)
	if err != nil {
		return "", nil, err
	}
	sources := payload.ByModel[normalizedModel]
	if len(sources) == 0 {
		modelAvailable, err := hasEnabledGroupModelWithDB(db, normalizedModel)
		if err != nil {
			return "", nil, err
		}
		return "", nil, &EntitlementUnavailableError{
			Model:            normalizedModel,
			ModelUnavailable: !modelAvailable,
		}
	}
	source := sources[0]
	return source.GroupID, &source, nil
}

func ResolveUserEntitlementGroupForModel(ctx context.Context, userID string, modelName string) (string, *UserEntitlementSource, error) {
	return ResolveUserEntitlementGroupForModelWithDB(ctx, DB, userID, modelName)
}
