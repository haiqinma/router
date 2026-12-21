package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/common/random"
)

// Balance refresh is measured in YYC, independently of reserved model tokens.
const balanceCacheRefreshThresholdYYC int64 = 500

var (
	TokenCacheSeconds         = config.SyncFrequency
	UserId2QuotaCacheSeconds  = config.SyncFrequency
	UserId2StatusCacheSeconds = config.SyncFrequency
	GroupModelsCacheSeconds   = config.SyncFrequency
)

func yycVersionCacheNamespace() string {
	return fmt.Sprintf("v%d", YYCLedgerCurrentVersion)
}

func tokenCacheKey(key string) string {
	return fmt.Sprintf("token:%s:%s", yycVersionCacheNamespace(), key)
}

func CacheGetTokenByKey(key string) (*Token, error) {
	keyCol := `"key"`
	var token Token
	if !common.RedisEnabled {
		err := DB.Where(keyCol+" = ?", key).First(&token).Error
		return &token, err
	}
	tokenObjectString, err := common.RedisGet(tokenCacheKey(key))
	if err != nil {
		err := DB.Where(keyCol+" = ?", key).First(&token).Error
		if err != nil {
			return nil, err
		}
		jsonBytes, err := json.Marshal(token)
		if err != nil {
			return nil, err
		}
		err = common.RedisSet(tokenCacheKey(key), string(jsonBytes), time.Duration(TokenCacheSeconds)*time.Second)
		if err != nil {
			logger.SysError("Redis set token error: " + err.Error())
		}
		return &token, nil
	}
	err = json.Unmarshal([]byte(tokenObjectString), &token)
	return &token, err
}

func InvalidateTokenCache(key string) error {
	normalizedKey := strings.TrimSpace(key)
	if normalizedKey == "" || !common.RedisEnabled {
		return nil
	}
	return common.RedisDel(tokenCacheKey(normalizedKey))
}

func fetchAndUpdateUserQuota(ctx context.Context, id string) (quota int64, err error) {
	quota, err = GetEffectiveUserBalanceAmount(id)
	if err != nil {
		return 0, err
	}
	err = common.RedisSet(userQuotaCacheKey(id), fmt.Sprintf("%d", quota), time.Duration(UserId2QuotaCacheSeconds)*time.Second)
	if err != nil {
		logger.Error(ctx, "Redis set user quota error: "+err.Error())
	}
	return
}

func userQuotaCacheKey(id string) string {
	return fmt.Sprintf("user_quota:%s:%s", yycVersionCacheNamespace(), strings.TrimSpace(id))
}

func userGroupQuotaCacheKey(id string, groupID string) string {
	return fmt.Sprintf("user_quota:%s:%s:lot_group:%s", yycVersionCacheNamespace(), strings.TrimSpace(id), strings.TrimSpace(groupID))
}

func fetchAndUpdateUserQuotaForGroup(ctx context.Context, id string, groupID string) (quota int64, err error) {
	normalizedGroupID := strings.TrimSpace(groupID)
	if normalizedGroupID == "" {
		return fetchAndUpdateUserQuota(ctx, id)
	}
	quota, err = GetEffectiveUserBalanceAmountForGroup(id, normalizedGroupID)
	if err != nil {
		return 0, err
	}
	err = common.RedisSet(userGroupQuotaCacheKey(id, normalizedGroupID), fmt.Sprintf("%d", quota), time.Duration(UserId2QuotaCacheSeconds)*time.Second)
	if err != nil {
		logger.Error(ctx, "Redis set user group quota error: "+err.Error())
	}
	return quota, nil
}

func CacheGetUserQuota(ctx context.Context, id string) (quota int64, err error) {
	if !common.RedisEnabled {
		return GetEffectiveUserBalanceAmount(id)
	}
	quotaString, err := common.RedisGet(userQuotaCacheKey(id))
	if err != nil {
		return fetchAndUpdateUserQuota(ctx, id)
	}
	quota, err = strconv.ParseInt(quotaString, 10, 64)
	if err != nil {
		return 0, nil
	}
	if quota <= balanceCacheRefreshThresholdYYC {
		logger.Infof(ctx, "user %s's cached quota is too low: %d, refreshing from db", id, quota)
		return fetchAndUpdateUserQuota(ctx, id)
	}
	return quota, nil
}

func CacheGetUserQuotaForGroup(ctx context.Context, id string, groupID string) (quota int64, err error) {
	normalizedGroupID := strings.TrimSpace(groupID)
	if normalizedGroupID == "" {
		return CacheGetUserQuota(ctx, id)
	}
	if !common.RedisEnabled {
		return GetEffectiveUserBalanceAmountForGroup(id, normalizedGroupID)
	}
	quotaString, err := common.RedisGet(userGroupQuotaCacheKey(id, normalizedGroupID))
	if err != nil {
		return fetchAndUpdateUserQuotaForGroup(ctx, id, normalizedGroupID)
	}
	quota, err = strconv.ParseInt(quotaString, 10, 64)
	if err != nil {
		return 0, nil
	}
	if quota <= balanceCacheRefreshThresholdYYC {
		logger.Infof(ctx, "user %s group %s cached quota is too low: %d, refreshing from db", id, normalizedGroupID, quota)
		return fetchAndUpdateUserQuotaForGroup(ctx, id, normalizedGroupID)
	}
	return quota, nil
}

func CacheUpdateUserQuota(ctx context.Context, id string) error {
	if !common.RedisEnabled {
		return nil
	}
	_, err := fetchAndUpdateUserQuota(ctx, id)
	return err
}

func CacheUpdateUserQuotaForGroup(ctx context.Context, id string, groupID string) error {
	if strings.TrimSpace(groupID) == "" {
		return nil
	}
	if !common.RedisEnabled {
		return nil
	}
	_, err := fetchAndUpdateUserQuotaForGroup(ctx, id, groupID)
	return err
}

func CacheDecreaseUserQuota(id string, quota int64) error {
	if !common.RedisEnabled {
		return nil
	}
	err := common.RedisDecrease(userQuotaCacheKey(id), int64(quota))
	return err
}

func CacheDecreaseUserQuotaForGroup(id string, groupID string, quota int64) error {
	normalizedGroupID := strings.TrimSpace(groupID)
	if normalizedGroupID == "" {
		return nil
	}
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisDecrease(userGroupQuotaCacheKey(id, normalizedGroupID), int64(quota))
}

func CacheIsUserEnabled(userId string) (bool, error) {
	if !common.RedisEnabled {
		return IsUserEnabled(userId)
	}
	enabled, err := common.RedisGet(fmt.Sprintf("user_enabled:%s", userId))
	if err == nil {
		return enabled == "1", nil
	}

	userEnabled, err := IsUserEnabled(userId)
	if err != nil {
		return false, err
	}
	enabled = "0"
	if userEnabled {
		enabled = "1"
	}
	err = common.RedisSet(fmt.Sprintf("user_enabled:%s", userId), enabled, time.Duration(UserId2StatusCacheSeconds)*time.Second)
	if err != nil {
		logger.SysError("Redis set user enabled error: " + err.Error())
	}
	// The database result remains authoritative when the cache cannot be filled.
	return userEnabled, nil
}

func CacheGetGroupModels(ctx context.Context, group string) ([]string, error) {
	if !common.RedisEnabled {
		return GetGroupModels(ctx, group)
	}
	modelsStr, err := common.RedisGet(fmt.Sprintf("group_models:%s", group))
	if err == nil {
		return strings.Split(modelsStr, ","), nil
	}
	models, err := GetGroupModels(ctx, group)
	if err != nil {
		return nil, err
	}
	err = common.RedisSet(fmt.Sprintf("group_models:%s", group), strings.Join(models, ","), time.Duration(GroupModelsCacheSeconds)*time.Second)
	if err != nil {
		logger.SysError("Redis set group models error: " + err.Error())
	}
	return models, nil
}

var group2model2channels map[string]map[string][]*ChannelCandidate
var group2model2channel2upstream map[string]map[string]map[string]string
var channel2model2endpointEnabled map[string]map[string]map[string]bool
var channel2model2endpointBaseURL map[string]map[string]map[string]string
var channel2model2endpointBinding map[string]map[string]map[string]ChannelModelEndpoint
var channel2model2endpointPolicy map[string]map[string]map[string][]ChannelModelEndpointPolicy
var channelSyncLock sync.RWMutex

// Serialize builders so an older snapshot cannot overwrite a newer one.
var channelRebuildLock sync.Mutex

func InitChannelCache() {
	rebuildChannelCache()
}

func rebuildChannelCache() bool {
	channelRebuildLock.Lock()
	defer channelRebuildLock.Unlock()
	var channels []*ChannelCandidate
	if err := DB.Where("status IN ?", []int{ChannelStatusEnabled, ChannelStatusHalfOpen}).Find(&channels).Error; err != nil {
		logger.SysError("failed to load channels: " + err.Error())
		return false
	}
	if err := HydrateChannelCandidatesWithModels(DB, channels); err != nil {
		logger.SysError("failed to hydrate channel models for cache: " + err.Error())
		return false
	}
	var rows []*GroupModelChannel
	if err := DB.Find(&rows).Error; err != nil {
		logger.SysError("failed to load channel group mappings: " + err.Error())
		return false
	}
	endpointRows := make([]ChannelModelEndpoint, 0)
	if err := DB.Find(&endpointRows).Error; err != nil {
		logger.SysError("failed to load channel model endpoint cache: " + err.Error())
		return false
	}
	policyRows := make([]ChannelModelEndpointPolicy, 0)
	if err := DB.Find(&policyRows).Error; err != nil {
		logger.SysError("failed to load channel model endpoint policy cache: " + err.Error())
		return false
	}
	groups := make(map[string]bool)
	for _, row := range rows {
		groupName := strings.TrimSpace(row.Group)
		if groupName == "" {
			continue
		}
		groups[groupName] = true
	}
	newGroup2model2channels := make(map[string]map[string][]*ChannelCandidate)
	newGroup2model2channel2upstream := make(map[string]map[string]map[string]string)
	newChannel2model2endpointEnabled := buildChannelModelEndpointSupportCache(endpointRows)
	newChannel2model2endpointBaseURL := buildChannelModelEndpointBaseURLCache(endpointRows)
	newChannel2model2endpointBinding := buildChannelModelEndpointBindingCache(endpointRows)
	newChannel2model2endpointPolicy := buildChannelModelEndpointPolicyCache(policyRows)
	for group := range groups {
		newGroup2model2channels[group] = make(map[string][]*ChannelCandidate)
		newGroup2model2channel2upstream[group] = make(map[string]map[string]string)
	}
	channelByID := make(map[string]*ChannelCandidate, len(channels))
	for _, channel := range channels {
		if channel == nil {
			continue
		}
		channel.NormalizeIdentity()
		channelID := strings.TrimSpace(channel.Id)
		if channelID == "" {
			continue
		}
		channelByID[channelID] = channel
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		groupName := strings.TrimSpace(row.Group)
		modelName := strings.TrimSpace(row.Model)
		channelID := strings.TrimSpace(row.ChannelId)
		if groupName == "" || modelName == "" || channelID == "" {
			continue
		}
		channel, ok := channelByID[channelID]
		if !ok {
			continue
		}
		if _, ok := newGroup2model2channels[groupName][modelName]; !ok {
			newGroup2model2channels[groupName][modelName] = make([]*ChannelCandidate, 0)
		}
		if _, ok := newGroup2model2channel2upstream[groupName][modelName]; !ok {
			newGroup2model2channel2upstream[groupName][modelName] = make(map[string]string)
		}
		newGroup2model2channels[groupName][modelName] = append(
			newGroup2model2channels[groupName][modelName],
			CloneChannelWithPriority(channel, resolveRuntimeChannelPriority(channel, row.GetPriority())),
		)
		newGroup2model2channel2upstream[groupName][modelName][channelID] = NormalizeGroupModelChannelUpstreamModel(modelName, row.UpstreamModel)
	}

	// sort by priority
	for group, model2channels := range newGroup2model2channels {
		for model, channels := range model2channels {
			sort.Slice(channels, func(i, j int) bool {
				leftPriority := channels[i].GetPriority()
				rightPriority := channels[j].GetPriority()
				if leftPriority != rightPriority {
					return leftPriority > rightPriority
				}
				return strings.TrimSpace(channels[i].Id) < strings.TrimSpace(channels[j].Id)
			})
			newGroup2model2channels[group][model] = channels
		}
	}

	channelSyncLock.Lock()
	group2model2channels = newGroup2model2channels
	group2model2channel2upstream = newGroup2model2channel2upstream
	channel2model2endpointEnabled = newChannel2model2endpointEnabled
	channel2model2endpointBaseURL = newChannel2model2endpointBaseURL
	channel2model2endpointBinding = newChannel2model2endpointBinding
	channel2model2endpointPolicy = newChannel2model2endpointPolicy
	channelSyncLock.Unlock()
	logger.SysLog("channels synced from database")
	return true
}

func resolveRuntimeChannelPriority(channel *ChannelCandidate, priority int64) int64 {
	if channel != nil && channel.Status == ChannelStatusHalfOpen {
		return ChannelHalfOpenPriority
	}
	return priority
}

var ErrNoChannelCandidate = errors.New("channel not found")

func CacheListSatisfiedChannels(group string, model string) ([]*ChannelCandidate, error) {
	if !config.MemoryCacheEnabled {
		channels, err := ListSatisfiedChannels(group, model)
		if err != nil {
			return nil, err
		}
		return channels, nil
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()
	channels := group2model2channels[group][model]
	if len(channels) == 0 {
		return nil, ErrNoChannelCandidate
	}
	result := make([]*ChannelCandidate, 0, len(channels))
	result = append(result, channels...)
	return result, nil
}

type ChannelCandidateStats struct {
	ListedCount           int
	EndpointFilteredCount int
	FilteredCandidates    []ChannelCandidateFilter
}

type ChannelCandidateFilter struct {
	ChannelID string
	Reason    string
}

func CacheListSatisfiedChannelsForRequestWithStats(group string, model string, requestPath string) ([]*ChannelCandidate, ChannelCandidateStats, error) {
	channels, managedErr := CacheListSatisfiedChannels(group, model)
	if managedErr != nil && !errors.Is(managedErr, ErrNoChannelCandidate) {
		return nil, ChannelCandidateStats{}, managedErr
	}
	if managedErr != nil {
		channels = []*ChannelCandidate{}
	}
	filtered, err := cacheFilterChannelsByRequestEndpoint(group, channels, model, requestPath)
	if err != nil {
		return nil, ChannelCandidateStats{}, err
	}
	supplyChannels, supplyErr := ListGroupSupplyChannelsForRequest(group, model, requestPath)
	if supplyErr != nil {
		return nil, ChannelCandidateStats{}, supplyErr
	}
	if len(supplyChannels) > 0 {
		filtered = append(filtered, supplyChannels...)
		sort.SliceStable(filtered, func(i, j int) bool {
			leftPriority := filtered[i].GetPriority()
			rightPriority := filtered[j].GetPriority()
			if leftPriority != rightPriority {
				return leftPriority > rightPriority
			}
			return strings.TrimSpace(filtered[i].Id) < strings.TrimSpace(filtered[j].Id)
		})
	}
	if managedErr != nil && len(filtered) == 0 {
		return nil, ChannelCandidateStats{}, managedErr
	}
	eligible := make(map[string]struct{}, len(filtered))
	for _, channel := range filtered {
		if channel != nil {
			eligible[strings.TrimSpace(channel.Id)] = struct{}{}
		}
	}
	filteredCandidates := make([]ChannelCandidateFilter, 0)
	for _, channel := range channels {
		if channel == nil {
			continue
		}
		channelID := strings.TrimSpace(channel.Id)
		if channelID == "" {
			continue
		}
		if _, ok := eligible[channelID]; !ok {
			filteredCandidates = append(filteredCandidates, ChannelCandidateFilter{
				ChannelID: channelID,
				Reason:    "endpoint_unsupported",
			})
		}
	}
	return filtered, ChannelCandidateStats{
		ListedCount:           len(channels) + len(supplyChannels),
		EndpointFilteredCount: len(filtered),
		FilteredCandidates:    filteredCandidates,
	}, nil
}

func CacheListSatisfiedChannelsForRequest(group string, model string, requestPath string) ([]*ChannelCandidate, error) {
	channels, _, err := CacheListSatisfiedChannelsForRequestWithStats(group, model, requestPath)
	return channels, err
}

func CacheGetChannelModelEndpointSupport(channelID string, modelCandidates ...string) map[string]bool {
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedCandidates := normalizeTrimmedValuesPreserveOrder(modelCandidates)
	if normalizedChannelID == "" || len(normalizedCandidates) == 0 {
		return nil
	}
	if config.MemoryCacheEnabled {
		channelSyncLock.RLock()
		modelMap := channel2model2endpointEnabled[normalizedChannelID]
		for _, modelName := range normalizedCandidates {
			if endpointMap, ok := modelMap[modelName]; ok && len(endpointMap) > 0 {
				result := make(map[string]bool, len(endpointMap))
				for endpoint, enabled := range endpointMap {
					result[endpoint] = enabled
				}
				channelSyncLock.RUnlock()
				return result
			}
		}
		channelSyncLock.RUnlock()
	}
	for _, modelName := range normalizedCandidates {
		supportByChannelID, err := listChannelModelEndpointSupportByChannelIDsWithDB(DB, []string{normalizedChannelID}, modelName)
		if err != nil {
			logger.SysError("load channel model endpoint support failed: " + err.Error())
			continue
		}
		endpointMap := supportByChannelID[normalizedChannelID]
		if len(endpointMap) == 0 {
			continue
		}
		result := make(map[string]bool, len(endpointMap))
		for endpoint, enabled := range endpointMap {
			result[endpoint] = enabled
		}
		return result
	}
	return nil
}

func CacheGetChannelModelEndpointBaseURL(channelID string, requestPath string, modelCandidates ...string) string {
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(requestPath)
	normalizedCandidates := normalizeTrimmedValuesPreserveOrder(modelCandidates)
	if normalizedChannelID == "" || normalizedEndpoint == "" || len(normalizedCandidates) == 0 {
		return ""
	}
	if config.MemoryCacheEnabled {
		channelSyncLock.RLock()
		modelMap := channel2model2endpointBaseURL[normalizedChannelID]
		for _, modelName := range normalizedCandidates {
			if endpointMap, ok := modelMap[modelName]; ok {
				if baseURL := normalizeConfiguredBaseURL(endpointMap[normalizedEndpoint]); baseURL != "" {
					channelSyncLock.RUnlock()
					return baseURL
				}
			}
		}
		channelSyncLock.RUnlock()
	}
	rows, err := listChannelModelEndpointRowsByChannelIDWithDB(DB, normalizedChannelID)
	if err != nil {
		logger.SysError("load channel model endpoint base url failed: " + err.Error())
		return ""
	}
	for _, modelName := range normalizedCandidates {
		for _, row := range rows {
			if strings.TrimSpace(row.Model) != modelName {
				continue
			}
			if NormalizeRequestedChannelModelEndpoint(row.Endpoint) != normalizedEndpoint {
				continue
			}
			if baseURL := normalizeConfiguredBaseURL(row.BaseURL); baseURL != "" {
				return baseURL
			}
		}
	}
	return ""
}

// CacheGetChannelModelEndpointBinding returns the endpoint-level upstream
// access configuration. Empty adapter fields preserve the legacy channel
// default until an explicit binding is configured.
func CacheGetChannelModelEndpointBinding(channelID string, requestPath string, modelCandidates ...string) (ChannelModelEndpoint, bool) {
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(requestPath)
	normalizedCandidates := normalizeTrimmedValuesPreserveOrder(modelCandidates)
	if normalizedChannelID == "" || normalizedEndpoint == "" || len(normalizedCandidates) == 0 {
		return ChannelModelEndpoint{}, false
	}
	if config.MemoryCacheEnabled {
		channelSyncLock.RLock()
		modelMap := channel2model2endpointBinding[normalizedChannelID]
		for _, modelName := range normalizedCandidates {
			if endpointMap, ok := modelMap[modelName]; ok {
				if row, ok := endpointMap[normalizedEndpoint]; ok {
					channelSyncLock.RUnlock()
					return row, true
				}
			}
		}
		channelSyncLock.RUnlock()
	}
	rows, err := listChannelModelEndpointRowsByChannelIDWithDB(DB, normalizedChannelID)
	if err != nil {
		logger.SysError("load channel model endpoint binding failed: " + err.Error())
		return ChannelModelEndpoint{}, false
	}
	for _, modelName := range normalizedCandidates {
		for _, row := range rows {
			if strings.TrimSpace(row.Model) == modelName && NormalizeRequestedChannelModelEndpoint(row.Endpoint) == normalizedEndpoint {
				return row, true
			}
		}
	}
	return ChannelModelEndpoint{}, false
}

func CacheGetChannelModelEndpointPolicies(channelID string, endpoint string, modelCandidates ...string) []ChannelModelEndpointPolicy {
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(endpoint)
	normalizedCandidates := normalizeTrimmedValuesPreserveOrder(modelCandidates)
	if normalizedChannelID == "" || normalizedEndpoint == "" || len(normalizedCandidates) == 0 {
		return nil
	}
	if config.MemoryCacheEnabled {
		channelSyncLock.RLock()
		modelMap := channel2model2endpointPolicy[normalizedChannelID]
		for _, modelName := range normalizedCandidates {
			endpointMap, ok := modelMap[modelName]
			if !ok {
				continue
			}
			rows, ok := endpointMap[normalizedEndpoint]
			if !ok || len(rows) == 0 {
				continue
			}
			cloned := make([]ChannelModelEndpointPolicy, len(rows))
			copy(cloned, rows)
			channelSyncLock.RUnlock()
			return cloned
		}
		channelSyncLock.RUnlock()
	}
	rows, err := listChannelModelEndpointPoliciesByCandidatesWithDB(DB, normalizedChannelID, normalizedEndpoint, normalizedCandidates)
	if err != nil {
		logger.SysError("load channel model endpoint policies failed: " + err.Error())
		return nil
	}
	result := make([]ChannelModelEndpointPolicy, 0, len(rows))
	for _, row := range rows {
		if !row.Enabled {
			continue
		}
		result = append(result, row)
	}
	return result
}

func CacheGetChannelModelEndpointPolicy(channelID string, endpoint string, modelCandidates ...string) *ChannelModelEndpointPolicy {
	rows := CacheGetChannelModelEndpointPolicies(channelID, endpoint, modelCandidates...)
	if len(rows) == 0 {
		return nil
	}
	cloned := rows[0]
	return &cloned
}

func CacheGetChannelModelEndpointAccessPolicyBaseURL(channelID string, endpoint string, modelCandidates ...string) string {
	return ResolveChannelModelEndpointAccessPolicyBaseURL(CacheGetChannelModelEndpointPolicies(channelID, endpoint, modelCandidates...))
}

func ResolveChannelModelEndpointAccessPolicyBaseURL(rows []ChannelModelEndpointPolicy) string {
	for _, row := range rows {
		if !row.Enabled || NormalizeChannelEndpointPolicyTemplateKey(row.TemplateKey) != ChannelEndpointPolicyTemplateOverrideEndpointBaseURL {
			continue
		}
		accessPolicy, err := row.ParseAccessPolicy()
		if err != nil {
			logger.SysError("parse channel model endpoint access policy failed: " + err.Error())
			continue
		}
		if baseURL := normalizeConfiguredBaseURL(accessPolicy.BaseURL); baseURL != "" {
			return baseURL
		}
	}
	return ""
}

func buildChannelModelEndpointPolicyCache(rows []ChannelModelEndpointPolicy) map[string]map[string]map[string][]ChannelModelEndpointPolicy {
	result := make(map[string]map[string]map[string][]ChannelModelEndpointPolicy)
	for _, row := range rows {
		normalized := row
		NormalizeChannelModelEndpointPolicyRow(&normalized)
		if normalized.ChannelId == "" || normalized.Model == "" || normalized.Endpoint == "" || !normalized.Enabled {
			continue
		}
		if _, ok := result[normalized.ChannelId]; !ok {
			result[normalized.ChannelId] = make(map[string]map[string][]ChannelModelEndpointPolicy)
		}
		if _, ok := result[normalized.ChannelId][normalized.Model]; !ok {
			result[normalized.ChannelId][normalized.Model] = make(map[string][]ChannelModelEndpointPolicy)
		}
		result[normalized.ChannelId][normalized.Model][normalized.Endpoint] = append(result[normalized.ChannelId][normalized.Model][normalized.Endpoint], normalized)
	}
	return result
}

func CacheGetGroupModelMapping(group string, modelName string, channelID string) map[string]string {
	group = strings.TrimSpace(group)
	modelName = strings.TrimSpace(modelName)
	channelID = strings.TrimSpace(channelID)
	if group == "" || modelName == "" || channelID == "" {
		return nil
	}

	upstreamModel := ""
	if config.MemoryCacheEnabled {
		channelSyncLock.RLock()
		if groupModels, ok := group2model2channel2upstream[group]; ok {
			if channelMappings, ok := groupModels[modelName]; ok {
				upstreamModel = strings.TrimSpace(channelMappings[channelID])
			}
		}
		channelSyncLock.RUnlock()
	} else {
		groupCol := `"group"`
		record := GroupModelChannel{}
		if err := DB.Where(groupCol+" = ? AND model = ? AND channel_id = ?", group, modelName, channelID).Take(&record).Error; err == nil {
			upstreamModel = NormalizeGroupModelChannelUpstreamModel(modelName, record.UpstreamModel)
		}
	}

	upstreamModel = strings.TrimSpace(upstreamModel)
	if upstreamModel == "" || upstreamModel == modelName {
		return nil
	}
	return map[string]string{
		modelName: upstreamModel,
	}
}

const channelCacheVersionKey = "router:channel_cache_version"

func InvalidateChannelCache() {
	if common.RDB != nil {
		if err := common.RDB.Set(context.Background(), channelCacheVersionKey, random.GetUUID(), 0).Err(); err != nil {
			logger.SysError("publish channel cache version: " + err.Error())
		}
	}
	if config.MemoryCacheEnabled {
		InitChannelCache()
	}
}

func RefreshGroupModelChannelCachesForGroups(groupIDs ...string) {
	if common.RDB != nil {
		for _, groupID := range normalizeTrimmedValuesPreserveOrder(groupIDs) {
			if err := common.RedisDel(fmt.Sprintf("group_models:%s", groupID)); err != nil {
				logger.SysError("Redis delete group models error: " + err.Error())
			}
		}
	}
	InvalidateChannelCache()
}

func refreshGroupCatalogCaches(groupIDs ...string) {
	if common.RedisEnabled && common.RDB != nil {
		for _, groupID := range normalizeTrimmedValuesPreserveOrder(groupIDs) {
			if strings.ContainsAny(groupID, "*?[]\\") {
				continue
			}
			if err := common.RedisDelByPattern(userGroupQuotaCacheKey("*", groupID)); err != nil {
				logger.SysError("Redis delete group quota error: " + err.Error())
			}
		}
	}
	RefreshGroupModelChannelCachesForGroups(groupIDs...)
}

func RefreshUserGroupCaches(userIDs ...string) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	for _, userID := range normalizeTrimmedValuesPreserveOrder(userIDs) {
		if userID == "" {
			continue
		}
		if err := common.RedisDel(userQuotaCacheKey(userID)); err != nil {
			logger.SysError("Redis delete user quota error: " + err.Error())
		}
		if err := common.RedisDelByPattern(userGroupQuotaCacheKey(userID, "*")); err != nil {
			logger.SysError("Redis delete user group quota error: " + err.Error())
		}
	}
}

func SyncChannelCache(frequency int) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	fallback := time.Duration(frequency) * time.Second
	var version string
	var lastRefresh time.Time
	for range ticker.C {
		current, err := common.RedisGet(channelCacheVersionKey)
		if errors.Is(err, redis.Nil) {
			err = nil
		}
		if time.Since(lastRefresh) < fallback && (err != nil || current == version) {
			continue
		}
		if rebuildChannelCache() {
			lastRefresh = time.Now()
			if err == nil {
				version = current
			}
		}
	}
}

func CacheSelectRandomSatisfiedChannelForRequestExcluding(group string, model string, requestPath string, ignoreFirstPriority bool, excludedChannelIDs map[string]struct{}) (*ChannelCandidate, SatisfiedChannelSelectionStats, error) {
	channels, err := CacheListSatisfiedChannelsForRequest(group, model, requestPath)
	if err != nil {
		return nil, SatisfiedChannelSelectionStats{}, err
	}
	channel, stats := SelectRandomSatisfiedChannelWithStats(channels, ignoreFirstPriority, excludedChannelIDs)
	if channel == nil {
		return nil, stats, ErrNoChannelCandidate
	}
	return channel, stats, nil
}

func buildChannelModelEndpointSupportCache(rows []ChannelModelEndpoint) map[string]map[string]map[string]bool {
	result := make(map[string]map[string]map[string]bool)
	for _, row := range rows {
		channelID := strings.TrimSpace(row.ChannelId)
		modelName := strings.TrimSpace(row.Model)
		endpoint := NormalizeRequestedChannelModelEndpoint(row.Endpoint)
		if channelID == "" || modelName == "" || endpoint == "" {
			continue
		}
		if _, ok := result[channelID]; !ok {
			result[channelID] = make(map[string]map[string]bool)
		}
		if _, ok := result[channelID][modelName]; !ok {
			result[channelID][modelName] = make(map[string]bool)
		}
		result[channelID][modelName][endpoint] = row.Enabled
	}
	return result
}

func buildChannelModelEndpointBaseURLCache(rows []ChannelModelEndpoint) map[string]map[string]map[string]string {
	result := make(map[string]map[string]map[string]string)
	for _, row := range rows {
		channelID := strings.TrimSpace(row.ChannelId)
		modelName := strings.TrimSpace(row.Model)
		endpoint := NormalizeRequestedChannelModelEndpoint(row.Endpoint)
		baseURL := normalizeConfiguredBaseURL(row.BaseURL)
		if channelID == "" || modelName == "" || endpoint == "" || baseURL == "" {
			continue
		}
		if _, ok := result[channelID]; !ok {
			result[channelID] = make(map[string]map[string]string)
		}
		if _, ok := result[channelID][modelName]; !ok {
			result[channelID][modelName] = make(map[string]string)
		}
		result[channelID][modelName][endpoint] = baseURL
	}
	return result
}

func buildChannelModelEndpointBindingCache(rows []ChannelModelEndpoint) map[string]map[string]map[string]ChannelModelEndpoint {
	result := make(map[string]map[string]map[string]ChannelModelEndpoint)
	for _, row := range rows {
		channelID := strings.TrimSpace(row.ChannelId)
		modelName := strings.TrimSpace(row.Model)
		endpoint := NormalizeRequestedChannelModelEndpoint(row.Endpoint)
		if channelID == "" || modelName == "" || endpoint == "" {
			continue
		}
		if _, ok := result[channelID]; !ok {
			result[channelID] = make(map[string]map[string]ChannelModelEndpoint)
		}
		if _, ok := result[channelID][modelName]; !ok {
			result[channelID][modelName] = make(map[string]ChannelModelEndpoint)
		}
		row.ChannelId = channelID
		row.Model = modelName
		row.Endpoint = endpoint
		result[channelID][modelName][endpoint] = row
	}
	return result
}

func cacheFilterChannelsByRequestEndpoint(group string, channels []*ChannelCandidate, modelName string, requestPath string) ([]*ChannelCandidate, error) {
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(requestPath)
	if normalizedEndpoint == "" || len(channels) == 0 {
		result := make([]*ChannelCandidate, 0, len(channels))
		result = append(result, channels...)
		return result, nil
	}
	if !config.MemoryCacheEnabled {
		normalizedModelName := strings.TrimSpace(modelName)
		wrapped := make(map[string]map[string]map[string]bool, len(channels))
		for _, channel := range channels {
			if channel == nil {
				continue
			}
			channelID := strings.TrimSpace(channel.Id)
			candidates := endpointLookupCandidatesForChannel(group, normalizedModelName, channelID, nil)
			endpointMap := CacheGetChannelModelEndpointSupport(channelID, candidates...)
			if len(endpointMap) == 0 || normalizedModelName == "" {
				continue
			}
			wrapped[channelID] = map[string]map[string]bool{
				normalizedModelName: endpointMap,
			}
		}
		return filterChannelsByRequestEndpoint(channels, modelName, requestPath, wrapped), nil
	}
	channelSyncLock.RLock()
	supportByChannelID := channel2model2endpointEnabled
	upstreamByGroup := group2model2channel2upstream
	channelSyncLock.RUnlock()
	return filterChannelsByRequestEndpointWithMappings(group, channels, modelName, requestPath, supportByChannelID, upstreamByGroup), nil
}

func filterChannelsByRequestEndpoint(channels []*ChannelCandidate, modelName string, requestPath string, supportByChannelID map[string]map[string]map[string]bool) []*ChannelCandidate {
	return filterChannelsByRequestEndpointWithMappings("", channels, modelName, requestPath, supportByChannelID, nil)
}

func filterChannelsByRequestEndpointWithMappings(group string, channels []*ChannelCandidate, modelName string, requestPath string, supportByChannelID map[string]map[string]map[string]bool, upstreamByGroup map[string]map[string]map[string]string) []*ChannelCandidate {
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(requestPath)
	if normalizedEndpoint == "" || len(channels) == 0 {
		result := make([]*ChannelCandidate, 0, len(channels))
		result = append(result, channels...)
		return result
	}
	result := make([]*ChannelCandidate, 0, len(channels))
	normalizedModelName := strings.TrimSpace(modelName)
	for _, channel := range channels {
		if channel == nil {
			continue
		}
		channelID := strings.TrimSpace(channel.Id)
		explicitSupport := map[string]bool(nil)
		if groupModels, ok := supportByChannelID[channelID]; ok {
			for _, candidate := range endpointLookupCandidatesForChannel(group, normalizedModelName, channelID, upstreamByGroup) {
				explicitSupport = groupModels[candidate]
				if len(explicitSupport) > 0 {
					break
				}
			}
		}
		if supported, explicit := IsChannelModelRequestEndpointSupportedByEndpointMap(explicitSupport, requestPath); explicit && supported {
			result = append(result, channel)
		}
	}
	return result
}

func endpointLookupCandidatesForChannel(group string, modelName string, channelID string, upstreamByGroup map[string]map[string]map[string]string) []string {
	candidates := NormalizeProviderLookupCandidates(modelName)
	normalizedGroup := strings.TrimSpace(group)
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedModelName := strings.TrimSpace(modelName)
	if normalizedGroup == "" || normalizedChannelID == "" {
		return candidates
	}
	if len(upstreamByGroup) > 0 {
		upstream := ""
		if modelMap := upstreamByGroup[normalizedGroup]; len(modelMap) > 0 {
			if channelMap := modelMap[normalizedModelName]; len(channelMap) > 0 {
				upstream = strings.TrimSpace(channelMap[normalizedChannelID])
			}
		}
		if upstream == "" || upstream == normalizedModelName {
			return candidates
		}
		return NormalizeProviderLookupCandidates(upstream)
	}
	if mapping := CacheGetGroupModelMapping(normalizedGroup, normalizedModelName, normalizedChannelID); len(mapping) > 0 {
		if upstream := strings.TrimSpace(mapping[normalizedModelName]); upstream != "" && upstream != normalizedModelName {
			return NormalizeProviderLookupCandidates(upstream)
		}
	}
	return normalizeTrimmedValuesPreserveOrder(candidates)
}
