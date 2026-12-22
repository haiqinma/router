package controller

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/common/helper"
	"github.com/yeying-community/router/common/logger"
	commonutils "github.com/yeying-community/router/common/utils"
	"github.com/yeying-community/router/internal/admin/healthtrend"
	"github.com/yeying-community/router/internal/admin/model"
	relay "github.com/yeying-community/router/internal/relay"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
)

// coarse provider matcher to avoid misclassification when channels share the same API style
func modelBelongsToProvider(provider string, model string) bool {
	p := strings.ToLower(provider)
	m := strings.ToLower(model)
	switch p {
	case "openai", "openai-sb":
		return strings.HasPrefix(m, "gpt-") ||
			strings.HasPrefix(m, "o1") ||
			strings.HasPrefix(m, "o3") ||
			strings.HasPrefix(m, "chatgpt") ||
			strings.HasPrefix(m, "text-embedding") ||
			strings.HasPrefix(m, "whisper") ||
			strings.HasPrefix(m, "dall-") ||
			strings.HasPrefix(m, "tts-")
	case "anthropic":
		return strings.HasPrefix(m, "claude-")
	case "deepseek":
		return strings.HasPrefix(m, "deepseek-")
	case "gemini", "vertexai":
		return strings.HasPrefix(m, "gemini")
	default:
		// fallback: if provider name appears inside model string
		return strings.Contains(m, p)
	}
}

func filterModelsByProvider(models []string, provider string) []string {
	if provider == "" {
		return models
	}
	filtered := make([]string, 0, len(models))
	for _, modelName := range models {
		if commonutils.MatchProvider(modelName, "", provider) {
			filtered = append(filtered, modelName)
		}
	}
	return filtered
}

type OpenAIModelPermission struct {
	Id                 string  `json:"id"`
	Object             string  `json:"object"`
	Created            int     `json:"created"`
	AllowCreateEngine  bool    `json:"allow_create_engine"`
	AllowSampling      bool    `json:"allow_sampling"`
	AllowLogprobs      bool    `json:"allow_logprobs"`
	AllowSearchIndices bool    `json:"allow_search_indices"`
	AllowView          bool    `json:"allow_view"`
	AllowFineTuning    bool    `json:"allow_fine_tuning"`
	Organization       string  `json:"organization"`
	Group              *string `json:"group"`
	IsBlocking         bool    `json:"is_blocking"`
}

type OpenAIModels struct {
	Id                 string                            `json:"id"`
	Object             string                            `json:"object"`
	Created            int                               `json:"created"`
	OwnedBy            string                            `json:"owned_by"`
	Tags               []string                          `json:"tags"`
	Specification      *model.ProviderModelSpecification `json:"specification,omitempty"`
	SupportedEndpoints []string                          `json:"supported_endpoints"`
	Permission         []OpenAIModelPermission           `json:"permission"`
	Root               string                            `json:"root"`
	Parent             *string                           `json:"parent"`
	// The following fields are optional OpenRouter-compatible catalog metadata.
	// They let SDKs and client UIs discover billing and capability information
	// without changing the OpenAI model contract.
	Pricing             *OpenRouterModelPricing      `json:"pricing,omitempty"`
	Architecture        *OpenRouterModelArchitecture `json:"architecture,omitempty"`
	SupportedParameters []string                     `json:"supported_parameters,omitempty"`
}

type OpenRouterModelPricing struct {
	Prompt     string `json:"prompt"`
	Completion string `json:"completion"`
}

type OpenRouterModelArchitecture struct {
	InputModalities  []string `json:"input_modalities,omitempty"`
	OutputModalities []string `json:"output_modalities,omitempty"`
}

type UserModelStatusPoint = healthtrend.Point

const userModelStatusFreshnessSeconds int64 = 2 * 60 * 60

type UserModelStatusItem struct {
	Model                       string                  `json:"model"`
	Provider                    string                  `json:"provider"`
	Tags                        []string                `json:"tags"`
	SupportedEndpoints          []string                `json:"supported_endpoints"`
	LifecycleStatus             string                  `json:"lifecycle_status"`
	AvailabilityStatus          string                  `json:"availability_status"`
	HealthLevel                 string                  `json:"health_level"`
	HealthScore                 int                     `json:"health_score"`
	HealthSource                string                  `json:"health_source"`
	ObservationState            string                  `json:"observation_state"`
	ChannelCount                int                     `json:"channel_count"`
	ChannelIDs                  []string                `json:"channel_ids,omitempty"`
	TestedChannelCount          int                     `json:"tested_channel_count"`
	TestedEndpointCount         int                     `json:"tested_endpoint_count"`
	SupportedCount              int                     `json:"supported_count"`
	UnsupportedCount            int                     `json:"unsupported_count"`
	PassRate                    float64                 `json:"pass_rate"`
	AvgLatencyMs                int64                   `json:"avg_latency_ms"`
	LastSignalAt                int64                   `json:"last_signal_at"`
	RuntimeFaultCount           int                     `json:"runtime_fault_count"`
	RuntimeFaults               []UserModelRuntimeFault `json:"runtime_faults,omitempty"`
	MissingUpstreamChannelCount int                     `json:"missing_upstream_channel_count"`
	HealthPoints                []UserModelStatusPoint  `json:"health_points"`
}

type UserModelRuntimeFault struct {
	ChannelID  string `json:"channel_id"`
	Scope      string `json:"scope"`
	Model      string `json:"model,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	Reason     string `json:"reason"`
	ReasonCode string `json:"reason_code,omitempty"`
	DisabledAt int64  `json:"disabled_at"`
}

type UserModelStatusSummary struct {
	ModelCount         int     `json:"model_count"`
	HealthyModelCount  int     `json:"healthy_model_count"`
	WarningModelCount  int     `json:"warning_model_count"`
	CriticalModelCount int     `json:"critical_model_count"`
	UnknownModelCount  int     `json:"unknown_model_count"`
	AvgPassRate        float64 `json:"avg_pass_rate"`
	AvgLatencyMs       int64   `json:"avg_latency_ms"`
}

type UserModelStatusPayload struct {
	Group       string                 `json:"group"`
	Summary     UserModelStatusSummary `json:"summary"`
	Models      []UserModelStatusItem  `json:"models"`
	GeneratedAt int64                  `json:"generated_at"`
}

var defaultModelPermissions = []OpenAIModelPermission{
	{
		Id:                 "modelperm-LwHkVFn8AcMItP432fKKDIKJ",
		Object:             "model_permission",
		Created:            1626777600,
		AllowCreateEngine:  true,
		AllowSampling:      true,
		AllowLogprobs:      true,
		AllowSearchIndices: false,
		AllowView:          true,
		AllowFineTuning:    false,
		Organization:       "*",
		Group:              nil,
		IsBlocking:         false,
	},
}

var loadGroupModelProvidersFn = model.ListGroupModelProviderMapByModels
var loadGroupModelSupportedEndpointsFn = listGroupModelSupportedEndpoints
var loadProviderModelTagsFn = model.LoadProviderModelTagMapByModelsWithDB
var loadProviderModelSpecificationsFn = model.LoadProviderModelSpecificationMapByModelsWithDB
var loadProviderProtocolModelsFn = loadDashboardProtocolModels
var loadSatisfiedChannelsFn = model.CacheListSatisfiedChannels
var buildRequestUserEntitlementModelsFn = model.BuildUserEntitlementModels

func openRouterPricing(detail model.ProviderModelDetail) *OpenRouterModelPricing {
	input, output := detail.InputPrice, detail.OutputPrice
	switch strings.ToLower(strings.TrimSpace(detail.PriceUnit)) {
	case "", "per_1k_tokens":
		input /= 1000
		output /= 1000
	case "per_1m_tokens":
		input /= 1000000
		output /= 1000000
	}
	if input < 0 || output < 0 {
		return nil
	}
	return &OpenRouterModelPricing{
		Prompt:     fmt.Sprintf("%.12g", input),
		Completion: fmt.Sprintf("%.12g", output),
	}
}

func openRouterCapabilities(spec *model.ProviderModelSpecification) (*OpenRouterModelArchitecture, []string) {
	if spec == nil || len(spec.Endpoints) == 0 {
		return nil, nil
	}
	inputSet := make(map[string]struct{})
	outputSet := make(map[string]struct{})
	parameterSet := make(map[string]struct{})
	for _, endpoint := range spec.Endpoints {
		for _, modality := range endpoint.InputModalities {
			if value := strings.TrimSpace(modality); value != "" {
				inputSet[value] = struct{}{}
			}
		}
		for _, modality := range endpoint.OutputModalities {
			if value := strings.TrimSpace(modality); value != "" {
				outputSet[value] = struct{}{}
			}
		}
		for parameter := range endpoint.Parameters {
			if value := strings.TrimSpace(parameter); value != "" {
				parameterSet[value] = struct{}{}
			}
		}
	}
	toSorted := func(values map[string]struct{}) []string {
		result := make([]string, 0, len(values))
		for value := range values {
			result = append(result, value)
		}
		sort.Strings(result)
		return result
	}
	input, output, parameters := toSorted(inputSet), toSorted(outputSet), toSorted(parameterSet)
	var architecture *OpenRouterModelArchitecture
	if len(input) > 0 || len(output) > 0 {
		architecture = &OpenRouterModelArchitecture{InputModalities: input, OutputModalities: output}
	}
	return architecture, parameters
}

type requestAvailableModels struct {
	ModelNames               []string
	PrimaryGroup             string
	ProviderByModel          map[string]string
	SourceGroupsByModel      map[string][]string
	PersonalEndpointsByModel map[string][]string
}

func ginRequestContext(c *gin.Context) context.Context {
	if c == nil || c.Request == nil {
		return context.Background()
	}
	return c.Request.Context()
}

const (
	userModelHealthLevelHealthy        = "healthy"
	userModelHealthLevelWarning        = "warning"
	userModelHealthLevelCritical       = "critical"
	userModelHealthLevelUnknown        = "unknown"
	userModelAvailabilityAvailable     = "available"
	userModelAvailabilityNoChannel     = "no_channel"
	userModelAvailabilityNoEndpoint    = "no_endpoint"
	userModelAvailabilityNotConfigured = "not_configured"
	userModelObservationObserved       = "observed"
	userModelObservationInsufficient   = "insufficient"
	userModelObservationStale          = "stale"
	userModelObservationNone           = "none"
)

var endpointSortOrder = map[string]int{
	model.ChannelModelEndpointChat:      10,
	model.ChannelModelEndpointResponses: 20,
	model.ChannelModelEndpointMessages:  30,
	model.ChannelModelEndpointRealtime:  35,
	model.ChannelModelEndpointImages:    40,
	model.ChannelModelEndpointImageEdit: 50,
	model.ChannelModelEndpointBatches:   60,
	model.ChannelModelEndpointAudio:     70,
	model.ChannelModelEndpointVideos:    80,
}

func sortModelEndpoints(endpoints []string) []string {
	normalized := model.NormalizeChannelModelIDsPreserveOrder(endpoints)
	if len(normalized) == 0 {
		return []string{}
	}
	sort.SliceStable(normalized, func(i, j int) bool {
		left := normalized[i]
		right := normalized[j]
		leftOrder, leftOk := endpointSortOrder[left]
		rightOrder, rightOk := endpointSortOrder[right]
		switch {
		case leftOk && rightOk && leftOrder != rightOrder:
			return leftOrder < rightOrder
		case leftOk && !rightOk:
			return true
		case !leftOk && rightOk:
			return false
		default:
			return left < right
		}
	})
	return normalized
}

func listGroupModelSupportedEndpoints(groupID string, modelNames []string) (map[string][]string, error) {
	normalizedGroupID := strings.TrimSpace(groupID)
	result := make(map[string][]string)
	if normalizedGroupID == "" {
		return result, nil
	}
	normalizedModels := model.NormalizeChannelModelIDsPreserveOrder(modelNames)
	for _, modelName := range normalizedModels {
		if strings.TrimSpace(modelName) == "" {
			continue
		}
		channels, err := model.CacheListSatisfiedChannels(normalizedGroupID, modelName)
		if err != nil {
			// Keep provider mapping strict, but endpoint metadata should not block /v1/models.
			continue
		}
		endpointSet := make(map[string]struct{})
		for _, channel := range channels {
			if channel == nil {
				continue
			}
			channelID := strings.TrimSpace(channel.Id)
			if channelID == "" {
				continue
			}
			modelCandidates := model.NormalizeProviderLookupCandidates(modelName)
			if mapping := model.CacheGetGroupModelMapping(normalizedGroupID, modelName, channelID); len(mapping) > 0 {
				if upstream := strings.TrimSpace(mapping[modelName]); upstream != "" {
					modelCandidates = model.NormalizeProviderLookupCandidates(upstream)
				}
			}
			enabledMap := model.CacheGetChannelModelEndpointSupport(channel.Id, modelCandidates...)
			if len(enabledMap) == 0 {
				continue
			}
			for endpoint, enabled := range enabledMap {
				if !enabled {
					continue
				}
				normalizedEndpoint := model.NormalizeRequestedChannelModelEndpoint(endpoint)
				if normalizedEndpoint == "" {
					continue
				}
				endpointSet[normalizedEndpoint] = struct{}{}
			}
		}
		if len(endpointSet) == 0 {
			continue
		}
		endpoints := make([]string, 0, len(endpointSet))
		for endpoint := range endpointSet {
			endpoints = append(endpoints, endpoint)
		}
		result[modelName] = sortModelEndpoints(endpoints)
	}
	return result, nil
}

func cloneDefaultModelPermissions() []OpenAIModelPermission {
	permissions := make([]OpenAIModelPermission, len(defaultModelPermissions))
	copy(permissions, defaultModelPermissions)
	return permissions
}

func resolveOwnedByFromProvider(provider string) (string, error) {
	normalizedProvider := commonutils.NormalizeProvider(provider)
	if normalizedProvider == "" || normalizedProvider == "custom" {
		return "", fmt.Errorf("missing canonical provider mapping")
	}
	return normalizedProvider, nil
}

func resolveProviderForDashboardProtocol(channelProtocol int) string {
	if channelProtocol <= 0 || channelProtocol >= len(relaychannel.ChannelProtocolNames) {
		return ""
	}
	switch relaychannel.NormalizeProtocolName(relaychannel.ChannelProtocolNames[channelProtocol]) {
	case "openai", "anthropic", "zhipu", "ali", "gemini", "moonshot", "baichuan", "minimax", "mistral", "groq", "lingyiwanwu", "stepfun", "cohere", "deepseek", "togetherai", "volcengine", "novita", "siliconflow", "xai", "baidu-v2":
		return commonutils.NormalizeProvider(relaychannel.ChannelProtocolNames[channelProtocol])
	default:
		return ""
	}
}

func loadDashboardProtocolModels(channelProtocol int) ([]string, error) {
	provider := resolveProviderForDashboardProtocol(channelProtocol)
	if provider != "" {
		return model.ListActiveProviderModelsWithDB(model.DB, provider)
	}
	adaptor := relay.GetAdaptor(relaychannel.ToAPIType(channelProtocol))
	if adaptor == nil {
		return nil, fmt.Errorf("unsupported channel protocol %d", channelProtocol)
	}
	meta := &meta.Meta{
		ChannelProtocol: channelProtocol,
	}
	adaptor.Init(meta)
	return adaptor.GetModelList(), nil
}

func buildDashboardChannelModelMap() map[int][]string {
	result := make(map[int][]string)
	for i := 1; i < relaychannel.Dummy; i++ {
		if strings.TrimSpace(relaychannel.ChannelProtocolNames[i]) == "" {
			continue
		}
		models, err := loadProviderProtocolModelsFn(i)
		if err != nil {
			models = []string{}
		}
		result[i] = models
	}
	return result
}

func resolveProviderFromEntitlementItem(item model.UserAvailableModel) string {
	if provider := model.NormalizeGroupModelProviderValue(item.Provider); provider != "" {
		return provider
	}
	for _, source := range item.Sources {
		if provider := model.NormalizeGroupModelProviderValue(source.Provider); provider != "" {
			return provider
		}
	}
	return ""
}

func groupIDsFromEntitlementSources(sources []model.UserEntitlementModelSource) []string {
	groupIDs := make([]string, 0, len(sources))
	seen := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		groupID := strings.TrimSpace(source.GroupID)
		if groupID == "" {
			continue
		}
		if _, ok := seen[groupID]; ok {
			continue
		}
		seen[groupID] = struct{}{}
		groupIDs = append(groupIDs, groupID)
	}
	return groupIDs
}

func buildEntitlementAvailableModels(payload model.UserEntitlementModelsPayload, requestedModels []string) requestAvailableModels {
	itemByModel := make(map[string]model.UserAvailableModel, len(payload.Items))
	for _, item := range payload.Items {
		modelName := strings.TrimSpace(item.Model)
		if modelName == "" {
			continue
		}
		itemByModel[modelName] = item
	}
	modelOrder := model.NormalizeChannelModelIDsPreserveOrder(payload.Models)
	if len(requestedModels) > 0 {
		modelOrder = model.NormalizeChannelModelIDsPreserveOrder(requestedModels)
	}
	resolved := requestAvailableModels{
		ModelNames:               []string{},
		ProviderByModel:          make(map[string]string),
		SourceGroupsByModel:      make(map[string][]string),
		PersonalEndpointsByModel: make(map[string][]string),
	}
	for _, modelName := range modelOrder {
		item, ok := itemByModel[modelName]
		if !ok {
			continue
		}
		groupIDs := groupIDsFromEntitlementSources(item.Sources)
		if len(groupIDs) == 0 {
			continue
		}
		if resolved.PrimaryGroup == "" {
			resolved.PrimaryGroup = groupIDs[0]
		}
		resolved.ModelNames = append(resolved.ModelNames, modelName)
		resolved.SourceGroupsByModel[modelName] = groupIDs
		if provider := resolveProviderFromEntitlementItem(item); provider != "" {
			resolved.ProviderByModel[modelName] = provider
		}
	}
	return resolved
}

func personalProviderEndpoints(protocol string, modelName string) []string {
	channel := model.PlatformChannel{Protocol: protocol}
	channelModels := model.BuildDefaultChannelModelsWithProtocol(
		[]string{modelName},
		channel.GetChannelProtocol(),
	)
	if len(channelModels) == 0 {
		return []string{}
	}
	return append([]string(nil), channelModels[0].Endpoints...)
}

func addPersonalChannelModels(
	resolved requestAvailableModels,
	connections []model.PersonalChannel,
	requestedModels []string,
) requestAvailableModels {
	if resolved.ProviderByModel == nil {
		resolved.ProviderByModel = make(map[string]string)
	}
	if resolved.SourceGroupsByModel == nil {
		resolved.SourceGroupsByModel = make(map[string][]string)
	}
	if resolved.PersonalEndpointsByModel == nil {
		resolved.PersonalEndpointsByModel = make(map[string][]string)
	}

	requested := make(map[string]struct{}, len(requestedModels))
	for _, name := range model.NormalizeChannelModelIDsPreserveOrder(requestedModels) {
		requested[name] = struct{}{}
	}
	seen := make(map[string]struct{}, len(resolved.ModelNames))
	for _, name := range resolved.ModelNames {
		seen[name] = struct{}{}
	}

	for _, connection := range connections {
		if connection.Status != model.PersonalChannelStatusEnabled {
			continue
		}
		provider := model.NormalizeGroupModelProviderValue(connection.Protocol)
		if provider == "" {
			continue
		}
		for _, name := range model.NormalizeChannelModelIDsPreserveOrder(connection.Models) {
			if len(requested) > 0 {
				if _, allowed := requested[name]; !allowed {
					continue
				}
			}
			if _, exists := seen[name]; !exists {
				resolved.ModelNames = append(resolved.ModelNames, name)
				seen[name] = struct{}{}
			}
			if _, exists := resolved.ProviderByModel[name]; !exists {
				resolved.ProviderByModel[name] = provider
			}
			if len(resolved.SourceGroupsByModel[name]) == 0 && len(resolved.PersonalEndpointsByModel[name]) == 0 {
				resolved.PersonalEndpointsByModel[name] = personalProviderEndpoints(connection.Protocol, name)
			}
		}
	}
	return resolved
}

func resolveRequestAvailableModels(c *gin.Context) (requestAvailableModels, error) {
	resolved := requestAvailableModels{
		ModelNames:               []string{},
		ProviderByModel:          make(map[string]string),
		SourceGroupsByModel:      make(map[string][]string),
		PersonalEndpointsByModel: make(map[string][]string),
	}
	userID := strings.TrimSpace(c.GetString(ctxkey.Id))
	availableModelsRaw := strings.TrimSpace(c.GetString(ctxkey.AvailableModels))
	requestedModels := []string{}
	if availableModelsRaw != "" {
		requestedModels = model.NormalizeChannelModelIDsPreserveOrder(strings.Split(availableModelsRaw, ","))
	}
	if userID == "" {
		resolved.ModelNames = requestedModels
		return resolved, nil
	}
	payload, err := buildRequestUserEntitlementModelsFn(ginRequestContext(c), userID)
	if err != nil {
		return requestAvailableModels{}, err
	}
	resolved = buildEntitlementAvailableModels(payload, requestedModels)
	if !model.TokenAllowsPersonalGroup(c.GetString(ctxkey.PersonalRoutePolicy), c.GetStringSlice(ctxkey.TokenGroupOrder)) {
		return resolved, nil
	}
	connections := []model.PersonalChannel{}
	if model.DB != nil && model.DB.Migrator().HasTable(&model.PersonalChannel{}) {
		connections, err = model.ListRoutablePersonalChannels(userID)
		if err != nil {
			return requestAvailableModels{}, err
		}
	}
	return addPersonalChannelModels(resolved, connections, requestedModels), nil
}

func buildPublishedModelStatusAvailableModels(ctx context.Context) (requestAvailableModels, error) {
	resolved := requestAvailableModels{
		ModelNames:               []string{},
		ProviderByModel:          make(map[string]string),
		SourceGroupsByModel:      make(map[string][]string),
		PersonalEndpointsByModel: make(map[string][]string),
	}
	if model.DB == nil {
		return resolved, nil
	}
	groupRows := make([]model.GroupCatalog, 0)
	if err := model.DB.WithContext(ctx).
		Select("id", "enabled").
		Where("enabled = ?", true).
		Find(&groupRows).Error; err != nil {
		return requestAvailableModels{}, err
	}
	enabledGroups := make(map[string]struct{}, len(groupRows))
	for _, group := range groupRows {
		groupID := strings.TrimSpace(group.Id)
		if groupID != "" {
			enabledGroups[groupID] = struct{}{}
		}
	}
	if len(enabledGroups) == 0 {
		return resolved, nil
	}

	rows := make([]model.GroupModelChannel, 0)
	if err := model.DB.WithContext(ctx).
		Order(`"group" asc, model asc, channel_id asc`).
		Find(&rows).Error; err != nil {
		return requestAvailableModels{}, err
	}
	seenModels := make(map[string]struct{})
	seenSourceGroups := make(map[string]map[string]struct{})
	for _, row := range rows {
		groupID := strings.TrimSpace(row.Group)
		modelName := strings.TrimSpace(row.Model)
		if groupID == "" || modelName == "" {
			continue
		}
		if _, ok := enabledGroups[groupID]; !ok {
			continue
		}
		if _, ok := seenModels[modelName]; !ok {
			seenModels[modelName] = struct{}{}
			resolved.ModelNames = append(resolved.ModelNames, modelName)
		}
		if resolved.PrimaryGroup == "" {
			resolved.PrimaryGroup = groupID
		}
		if _, ok := seenSourceGroups[modelName]; !ok {
			seenSourceGroups[modelName] = make(map[string]struct{})
		}
		if _, ok := seenSourceGroups[modelName][groupID]; !ok {
			seenSourceGroups[modelName][groupID] = struct{}{}
			resolved.SourceGroupsByModel[modelName] = append(resolved.SourceGroupsByModel[modelName], groupID)
		}
		if provider := model.NormalizeGroupModelChannelProvider(row.Provider); provider != "" {
			if _, ok := resolved.ProviderByModel[modelName]; !ok {
				resolved.ProviderByModel[modelName] = provider
			}
		}
	}
	return resolved, nil
}

func loadRequestProviderMap(resolved requestAvailableModels) (map[string]string, error) {
	providerByModel := make(map[string]string, len(resolved.ProviderByModel))
	for modelName, provider := range resolved.ProviderByModel {
		providerByModel[modelName] = provider
	}
	missingModels := make([]string, 0)
	for _, modelName := range resolved.ModelNames {
		if strings.TrimSpace(providerByModel[modelName]) == "" {
			missingModels = append(missingModels, modelName)
		}
	}
	if len(missingModels) > 0 {
		groupProviders, err := loadGroupModelProvidersFn(resolved.PrimaryGroup, missingModels)
		if err != nil {
			return nil, err
		}
		for modelName, provider := range groupProviders {
			if _, exists := providerByModel[modelName]; !exists {
				providerByModel[modelName] = provider
			}
		}
	}
	return providerByModel, nil
}

func loadProviderModelLifecycleMap(providerByModel map[string]string, modelNames []string) (map[string]string, error) {
	result := make(map[string]string, len(modelNames))
	for _, modelName := range modelNames {
		result[modelName] = model.ProviderModelStatusActive
	}
	if model.DB == nil || !model.DB.Migrator().HasTable(model.ProviderModelsTableName) {
		return result, nil
	}
	providers := make([]string, 0)
	seenProviders := make(map[string]struct{})
	for _, modelName := range modelNames {
		provider := model.NormalizeGroupModelProviderValue(providerByModel[modelName])
		if provider == "" {
			continue
		}
		if _, ok := seenProviders[provider]; ok {
			continue
		}
		seenProviders[provider] = struct{}{}
		providers = append(providers, provider)
	}
	statusByKey := make(map[string]string)
	if len(providers) > 0 {
		rows := make([]model.ProviderModel, 0)
		if err := model.DB.Model(&model.ProviderModel{}).
			Select("provider", "model", "status").
			Where("provider IN ? AND model IN ? AND is_deleted = ?", providers, modelNames, false).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			key := model.NormalizeGroupModelProviderValue(row.Provider) + "::" + strings.TrimSpace(row.Model)
			statusByKey[key] = strings.TrimSpace(row.Status)
		}
	}
	for _, modelName := range modelNames {
		provider := model.NormalizeGroupModelProviderValue(providerByModel[modelName])
		status := statusByKey[provider+"::"+strings.TrimSpace(modelName)]
		if status == "" {
			status = model.ProviderModelStatusActive
		}
		result[modelName] = status
	}
	return result, nil
}

func loadUserModelRuntimeFaults(modelNames []string) (map[string][]UserModelRuntimeFault, error) {
	result := make(map[string][]UserModelRuntimeFault)
	if len(modelNames) == 0 || model.DB == nil {
		return result, nil
	}
	if !model.DB.Migrator().HasTable(model.GroupModelChannelsTableName) {
		return result, nil
	}
	enabledGroups := make(map[string]struct{})
	groupRows := make([]model.GroupCatalog, 0)
	if err := model.DB.Select("id").Where("enabled = ?", true).Find(&groupRows).Error; err != nil {
		return nil, err
	}
	for _, row := range groupRows {
		if groupID := strings.TrimSpace(row.Id); groupID != "" {
			enabledGroups[groupID] = struct{}{}
		}
	}
	routes := make([]model.GroupModelChannel, 0)
	if err := model.DB.Where("model IN ?", modelNames).Find(&routes).Error; err != nil {
		return nil, err
	}
	routesByChannel := make(map[string][]string)
	channelIDs := make([]string, 0)
	seenChannels := make(map[string]struct{})
	for _, route := range routes {
		groupID := strings.TrimSpace(route.Group)
		channelID := strings.TrimSpace(route.ChannelId)
		modelName := strings.TrimSpace(route.Model)
		if modelName == "" || channelID == "" {
			continue
		}
		if _, ok := enabledGroups[groupID]; !ok {
			continue
		}
		routesByChannel[channelID] = append(routesByChannel[channelID], modelName)
		if _, ok := seenChannels[channelID]; !ok {
			seenChannels[channelID] = struct{}{}
			channelIDs = append(channelIDs, channelID)
		}
	}
	if len(channelIDs) == 0 {
		return result, nil
	}
	states := []model.ChannelCircuitBreakerState{}
	var err error
	if model.DB.Migrator().HasTable((model.ChannelCircuitBreakerState{}).TableName()) {
		states, err = model.ListChannelCircuitBreakerStatesByChannelIDsWithDB(model.DB, channelIDs)
	}
	if err != nil {
		return nil, err
	}
	for _, state := range states {
		if state.State != model.ChannelCircuitBreakerStateCanceled && state.State != model.ChannelCircuitBreakerStateOpen {
			continue
		}
		reason := strings.TrimSpace(state.Reason)
		if reason == "" {
			reason = strings.TrimSpace(state.ReasonCode)
		}
		for _, modelName := range routesByChannel[strings.TrimSpace(state.ChannelId)] {
			result[modelName] = appendRuntimeFault(result[modelName], UserModelRuntimeFault{
				ChannelID:  strings.TrimSpace(state.ChannelId),
				Scope:      "channel",
				Reason:     reason,
				ReasonCode: strings.TrimSpace(state.ReasonCode),
				DisabledAt: state.DisabledAt,
			})
		}
	}
	disabledModels := []model.ChannelModel{}
	if model.DB.Migrator().HasTable((model.ChannelModel{}).TableName()) {
		err = model.DB.Where("disabled_at > 0 AND channel_id IN ? AND model IN ?", channelIDs, modelNames).
			Order("disabled_at desc, updated_at desc").Find(&disabledModels).Error
	}
	if err != nil {
		return nil, err
	}
	for _, row := range disabledModels {
		if strings.TrimSpace(row.DisabledBy) != "runtime" {
			continue
		}
		result[row.Model] = appendRuntimeFault(result[row.Model], UserModelRuntimeFault{
			ChannelID:  strings.TrimSpace(row.ChannelId),
			Scope:      "model",
			Model:      strings.TrimSpace(row.Model),
			Reason:     strings.TrimSpace(row.DisabledReason),
			DisabledAt: row.DisabledAt,
		})
	}
	disabledEndpoints := []model.ChannelModelEndpoint{}
	if model.DB.Migrator().HasTable((model.ChannelModelEndpoint{}).TableName()) {
		err = model.DB.Where("enabled = ? AND disabled_at > 0 AND channel_id IN ? AND model IN ?", false, channelIDs, modelNames).
			Order("disabled_at desc, updated_at desc").Find(&disabledEndpoints).Error
	}
	if err != nil {
		return nil, err
	}
	for _, row := range disabledEndpoints {
		if strings.TrimSpace(row.DisabledBy) != "runtime" {
			continue
		}
		result[row.Model] = appendRuntimeFault(result[row.Model], UserModelRuntimeFault{
			ChannelID:  strings.TrimSpace(row.ChannelId),
			Scope:      "endpoint",
			Model:      strings.TrimSpace(row.Model),
			Endpoint:   model.NormalizeRequestedChannelModelEndpoint(row.Endpoint),
			Reason:     strings.TrimSpace(row.DisabledReason),
			DisabledAt: row.DisabledAt,
		})
	}
	return result, nil
}

func appendRuntimeFault(rows []UserModelRuntimeFault, next UserModelRuntimeFault) []UserModelRuntimeFault {
	key := strings.Join([]string{next.ChannelID, next.Scope, next.Model, next.Endpoint, next.ReasonCode}, "::")
	for _, row := range rows {
		rowKey := strings.Join([]string{row.ChannelID, row.Scope, row.Model, row.Endpoint, row.ReasonCode}, "::")
		if rowKey == key {
			return rows
		}
	}
	return append(rows, next)
}

func sourceGroupsForModel(resolved requestAvailableModels, modelName string) []string {
	groupIDs := model.NormalizeChannelModelIDsPreserveOrder(resolved.SourceGroupsByModel[modelName])
	if len(groupIDs) == 0 {
		groupIDs = []string{strings.TrimSpace(resolved.PrimaryGroup)}
	}
	return groupIDs
}

func loadRequestSupportedEndpoints(resolved requestAvailableModels) (map[string][]string, error) {
	hasSourceGroups := false
	hasPersonalEndpoints := false
	for _, name := range resolved.ModelNames {
		if len(resolved.SourceGroupsByModel[name]) > 0 {
			hasSourceGroups = true
		}
		if len(resolved.PersonalEndpointsByModel[name]) > 0 {
			hasPersonalEndpoints = true
		}
	}
	if !hasSourceGroups && !hasPersonalEndpoints {
		return loadGroupModelSupportedEndpointsFn(resolved.PrimaryGroup, resolved.ModelNames)
	}

	endpointsByModel := make(map[string][]string, len(resolved.ModelNames))
	for _, modelName := range resolved.ModelNames {
		groupIDs := model.NormalizeChannelModelIDsPreserveOrder(resolved.SourceGroupsByModel[modelName])
		if len(groupIDs) == 0 {
			if len(resolved.PersonalEndpointsByModel[modelName]) > 0 {
				endpointsByModel[modelName] = sortModelEndpoints(resolved.PersonalEndpointsByModel[modelName])
				continue
			}
			if groupID := strings.TrimSpace(resolved.PrimaryGroup); groupID != "" {
				next, err := loadGroupModelSupportedEndpointsFn(groupID, []string{modelName})
				if err != nil {
					return nil, err
				}
				endpointsByModel[modelName] = sortModelEndpoints(next[modelName])
				continue
			}
			endpointsByModel[modelName] = []string{}
			continue
		}
		endpointSet := make(map[string]struct{})
		for _, groupID := range groupIDs {
			next, err := loadGroupModelSupportedEndpointsFn(groupID, []string{modelName})
			if err != nil {
				return nil, err
			}
			for _, endpoint := range next[modelName] {
				if normalized := model.NormalizeRequestedChannelModelEndpoint(endpoint); normalized != "" {
					endpointSet[normalized] = struct{}{}
				}
			}
		}
		endpoints := make([]string, 0, len(endpointSet))
		for endpoint := range endpointSet {
			endpoints = append(endpoints, endpoint)
		}
		endpointsByModel[modelName] = sortModelEndpoints(endpoints)
	}
	return endpointsByModel, nil
}

// Personal connections do not have a community group. Build their catalog
// from the same channel defaults used by the relay and apply the token scope.
func personalModelsForRequest(c *gin.Context) ([]OpenAIModels, error) {
	userID := strings.TrimSpace(c.GetString(ctxkey.Id))
	policy := model.NormalizePersonalRoutePolicy(c.GetString(ctxkey.PersonalRoutePolicy))
	if userID == "" || !model.TokenAllowsPersonalGroup(policy, c.GetStringSlice(ctxkey.TokenGroupOrder)) ||
		model.DB == nil || !model.DB.Migrator().HasTable(&model.PersonalChannel{}) {
		return nil, nil
	}

	connections, err := model.ListRoutablePersonalChannels(userID)
	if err != nil {
		return nil, err
	}
	scope := make(map[string]bool)
	for _, modelID := range model.NormalizeChannelModelIDsPreserveOrder(strings.Split(c.GetString(ctxkey.AvailableModels), ",")) {
		scope[modelID] = true
	}

	items := make([]OpenAIModels, 0)
	index := make(map[string]int)
	for _, connection := range connections {
		if connection.Status != model.PersonalChannelStatusEnabled {
			continue
		}
		protocol := relaychannel.TypeByProtocol(connection.Protocol)
		for _, row := range model.BuildDefaultChannelModelsWithProtocol(connection.Models, protocol) {
			if len(scope) > 0 && !scope[row.Model] {
				continue
			}
			if itemIndex, ok := index[row.Model]; ok {
				endpoints := append(items[itemIndex].SupportedEndpoints, row.Endpoints...)
				items[itemIndex].SupportedEndpoints = sortModelEndpoints(endpoints)
				continue
			}
			effectivePolicy := model.ResolvePersonalRoutePolicy(userID, &model.Token{RoutePolicy: policy}, row.Model)
			if effectivePolicy == model.PersonalRoutePolicyCommunityOnly {
				continue
			}
			index[row.Model] = len(items)
			items = append(items, OpenAIModels{
				Id:                 row.Model,
				Object:             "model",
				Created:            int(connection.CreatedAt),
				OwnedBy:            commonutils.NormalizeProvider(connection.Protocol),
				SupportedEndpoints: sortModelEndpoints(row.Endpoints),
				Permission:         cloneDefaultModelPermissions(),
				Root:               row.Model,
			})
		}
	}
	return items, nil
}

func buildOpenAIModelsForRequest(c *gin.Context) ([]OpenAIModels, map[string]OpenAIModels, error) {
	personal, err := personalModelsForRequest(c)
	if err != nil {
		return nil, nil, err
	}
	if model.NormalizePersonalRoutePolicy(c.GetString(ctxkey.PersonalRoutePolicy)) == model.PersonalRoutePolicyPersonalOnly {
		itemMap := make(map[string]OpenAIModels, len(personal))
		for _, item := range personal {
			itemMap[item.Id] = item
		}
		if personal == nil {
			personal = []OpenAIModels{}
		}
		return personal, itemMap, nil
	}
	resolved, err := resolveRequestAvailableModels(c)
	if err != nil {
		return nil, nil, err
	}
	modelNames := resolved.ModelNames
	providerByModel, err := loadRequestProviderMap(resolved)
	if err != nil {
		return nil, nil, err
	}
	endpointsByModel, err := loadRequestSupportedEndpoints(resolved)
	if err != nil {
		return nil, nil, err
	}
	tagsByModel, err := loadProviderModelTagsFn(model.DB, providerByModel, modelNames)
	if err != nil {
		return nil, nil, err
	}
	specificationsByModel, err := loadProviderModelSpecificationsFn(model.DB, providerByModel, modelNames)
	if err != nil {
		return nil, nil, err
	}
	// Load catalog details once so model discovery exposes pricing and capability
	// metadata in the same response used by OpenAI-compatible clients.
	providers := make([]string, 0, len(providerByModel))
	providerSet := make(map[string]struct{}, len(providerByModel))
	for _, provider := range providerByModel {
		provider = model.NormalizeGroupModelProviderValue(provider)
		if provider != "" {
			if _, ok := providerSet[provider]; !ok {
				providerSet[provider] = struct{}{}
				providers = append(providers, provider)
			}
		}
	}
	detailsByModel := make(map[string]model.ProviderModelDetail, len(modelNames))
	if model.DB != nil {
		detailsByProvider, err := model.LoadProviderModelDetailsMapForProviders(model.DB, providers)
		if err != nil {
			return nil, nil, err
		}
		for provider, details := range detailsByProvider {
			provider = model.NormalizeGroupModelProviderValue(provider)
			for _, detail := range details {
				if _, exists := detailsByModel[provider+"\x00"+detail.Model]; !exists {
					detailsByModel[provider+"\x00"+detail.Model] = detail
				}
			}
		}
	}
	items := make([]OpenAIModels, 0, len(modelNames))
	itemMap := make(map[string]OpenAIModels, len(modelNames))
	missingProviderModels := make([]string, 0)
	for _, modelName := range modelNames {
		ownedBy, resolveErr := resolveOwnedByFromProvider(providerByModel[modelName])
		if resolveErr != nil {
			missingProviderModels = append(missingProviderModels, modelName)
			continue
		}
		item := OpenAIModels{
			Id:                 modelName,
			Object:             "model",
			Created:            1626777600,
			OwnedBy:            ownedBy,
			Tags:               tagsByModel[modelName],
			Specification:      specificationsByModel[modelName],
			SupportedEndpoints: sortModelEndpoints(endpointsByModel[modelName]),
			Permission:         cloneDefaultModelPermissions(),
			Root:               modelName,
			Parent:             nil,
		}
		providerKey := model.NormalizeGroupModelProviderValue(providerByModel[modelName])
		if detail, ok := detailsByModel[providerKey+"\x00"+modelName]; ok {
			item.Pricing = openRouterPricing(detail)
			item.Architecture, item.SupportedParameters = openRouterCapabilities(detail.Specification)
		}
		items = append(items, item)
		itemMap[modelName] = item
	}
	if len(missingProviderModels) > 0 {
		return nil, nil, fmt.Errorf("provider mapping missing for group=%s models=%s", strings.TrimSpace(resolved.PrimaryGroup), strings.Join(missingProviderModels, ","))
	}
	for _, item := range personal {
		if _, exists := itemMap[item.Id]; !exists {
			items = append(items, item)
			itemMap[item.Id] = item
		}
	}
	return items, itemMap, nil
}

func clampUserModelStatusRate(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func userModelHealthLevelByScore(score int) string {
	switch {
	case score >= 85:
		return userModelHealthLevelHealthy
	case score >= 65:
		return userModelHealthLevelWarning
	case score > 0:
		return userModelHealthLevelCritical
	default:
		return userModelHealthLevelUnknown
	}
}

func calcUserModelStatus(item *UserModelStatusItem) {
	if item == nil {
		return
	}
	now := helper.GetTimestamp()
	// Historical points are useful for diagnosis, but only real traffic or a
	// fresh probe can represent the model's current health.
	if item.HealthSource == "none" || item.LastSignalAt <= 0 {
		item.ObservationState = userModelObservationNone
		item.HealthScore = 0
		item.HealthLevel = userModelHealthLevelUnknown
		return
	}
	if item.LastSignalAt < now-userModelStatusFreshnessSeconds {
		item.ObservationState = userModelObservationStale
		item.HealthScore = 0
		item.HealthLevel = userModelHealthLevelUnknown
		return
	}
	if item.SupportedCount+item.UnsupportedCount < 5 ||
		(item.ChannelCount > 0 && item.TestedChannelCount < item.ChannelCount) {
		item.ObservationState = userModelObservationInsufficient
	} else {
		item.ObservationState = userModelObservationObserved
	}
	score := 100.0
	if item.ChannelCount > 0 {
		coverageRate := float64(item.TestedChannelCount) / float64(item.ChannelCount)
		score -= (1 - clampUserModelStatusRate(coverageRate)) * 30
	} else {
		score -= 25
	}
	assertCount := item.SupportedCount + item.UnsupportedCount
	if assertCount > 0 {
		item.PassRate = clampUserModelStatusRate(float64(item.SupportedCount) / float64(assertCount))
		score -= (1 - item.PassRate) * 30
	} else {
		score -= 20
	}
	switch {
	case item.AvgLatencyMs >= 30000:
		score -= 20
	case item.AvgLatencyMs >= 15000:
		score -= 14
	case item.AvgLatencyMs >= 8000:
		score -= 8
	case item.AvgLatencyMs >= 3000:
		score -= 4
	default:
		if item.AvgLatencyMs <= 0 {
			score -= 6
		}
	}
	if item.LastSignalAt <= 0 {
		score -= 12
	}
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	item.HealthScore = int(score + 0.5)
	item.HealthLevel = userModelHealthLevelByScore(item.HealthScore)
}

type userModelTrafficBucketRow struct {
	ChannelID        string `gorm:"column:channel_id"`
	RequestModelName string `gorm:"column:request_model_name"`
	ActualModelName  string `gorm:"column:actual_model_name"`
	ModelName        string `gorm:"column:model_name"`
	BucketStart      int64  `gorm:"column:bucket_start"`
	SuccessCount     int64  `gorm:"column:success_count"`
	FailureCount     int64  `gorm:"column:failure_count"`
	LatencyTotal     int64  `gorm:"column:latency_total"`
	LatencyCount     int64  `gorm:"column:latency_count"`
	LastObservedAt   int64  `gorm:"column:last_observed_at"`
}

func (row userModelTrafficBucketRow) aggregate() healthtrend.Aggregate {
	return healthtrend.Aggregate{
		BucketStart:    row.BucketStart,
		SuccessCount:   row.SuccessCount,
		FailureCount:   row.FailureCount,
		LatencyTotal:   row.LatencyTotal,
		LatencyCount:   row.LatencyCount,
		LastObservedAt: row.LastObservedAt,
	}
}

func loadUserModelStatusTrafficRows(channelIDs []string, modelNames []string, since int64) ([]userModelTrafficBucketRow, error) {
	if model.LOG_DB == nil {
		return []userModelTrafficBucketRow{}, nil
	}
	normalizedChannelIDs := model.NormalizeChannelModelIDsPreserveOrder(channelIDs)
	normalizedModels := model.NormalizeChannelModelIDsPreserveOrder(modelNames)
	if len(normalizedChannelIDs) == 0 || len(normalizedModels) == 0 {
		return []userModelTrafficBucketRow{}, nil
	}
	rows := make([]userModelTrafficBucketRow, 0)
	bucketExpr := healthtrend.SQLBucketExpression(model.LOG_DB, "created_at")
	err := model.LOG_DB.Table(model.EventLogsTableName).
		Select(fmt.Sprintf(`
			channel_id,
			request_model_name,
			actual_model_name,
			model_name,
			%s AS bucket_start,
			SUM(CASE WHEN type = ? THEN 1 ELSE 0 END) AS success_count,
			SUM(CASE WHEN type = ? THEN 1 ELSE 0 END) AS failure_count,
			SUM(CASE WHEN elapsed_time > 0 THEN elapsed_time ELSE 0 END) AS latency_total,
			SUM(CASE WHEN elapsed_time > 0 THEN 1 ELSE 0 END) AS latency_count,
			MAX(created_at) AS last_observed_at
		`, bucketExpr), model.LogTypeConsume, model.LogTypeRelayFailure).
		Where("channel_id IN ?", normalizedChannelIDs).
		Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeRelayFailure}).
		Where("created_at >= ?", since).
		Where("(request_model_name IN ? OR actual_model_name IN ? OR model_name IN ?)", normalizedModels, normalizedModels, normalizedModels).
		Where("(type <> ? OR ((relay_error_type IS NULL OR LOWER(TRIM(relay_error_type)) <> ?) AND (relay_error_code IS NULL OR LOWER(TRIM(relay_error_code)) <> ?)))", model.LogTypeRelayFailure, "client_abort", "request_aborted").
		Group("channel_id, request_model_name, actual_model_name, model_name, bucket_start").
		Order("bucket_start asc").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func buildUserModelStatusPayload(c *gin.Context) (UserModelStatusPayload, error) {
	resolved, err := buildPublishedModelStatusAvailableModels(ginRequestContext(c))
	if err != nil {
		return UserModelStatusPayload{}, err
	}
	personalConnections := []model.PersonalChannel{}
	userID := strings.TrimSpace(c.GetString(ctxkey.Id))
	if userID != "" && model.DB != nil && model.DB.Migrator().HasTable(&model.PersonalChannel{}) {
		personalConnections, err = model.ListRoutablePersonalChannels(userID)
		if err != nil {
			return UserModelStatusPayload{}, err
		}
		resolved = addPersonalChannelModels(resolved, personalConnections, nil)
	}
	modelNames := resolved.ModelNames
	providerByModel, err := loadRequestProviderMap(resolved)
	if err != nil {
		return UserModelStatusPayload{}, err
	}
	lifecycleByModel, err := loadProviderModelLifecycleMap(providerByModel, modelNames)
	if err != nil {
		return UserModelStatusPayload{}, err
	}
	endpointsByModel, err := loadRequestSupportedEndpoints(resolved)
	if err != nil {
		return UserModelStatusPayload{}, err
	}
	runtimeFaultsByModel, err := loadUserModelRuntimeFaults(modelNames)
	if err != nil {
		return UserModelStatusPayload{}, err
	}
	tagsByModel, err := loadProviderModelTagsFn(model.DB, providerByModel, modelNames)
	if err != nil {
		return UserModelStatusPayload{}, err
	}

	channelIDsByModel := make(map[string][]string, len(modelNames))
	channelIDSetByModel := make(map[string]map[string]struct{}, len(modelNames))
	testModelCandidatesByModel := make(map[string][]string, len(modelNames))
	channelIDs := make([]string, 0)
	seenChannelIDs := make(map[string]struct{})
	for _, modelName := range modelNames {
		testModelCandidatesByModel[modelName] = append(testModelCandidatesByModel[modelName], modelName)
		channelIDSetByModel[modelName] = make(map[string]struct{})
		for _, userGroup := range sourceGroupsForModel(resolved, modelName) {
			channels, listErr := loadSatisfiedChannelsFn(userGroup, modelName)
			if listErr != nil {
				continue
			}
			for _, channel := range channels {
				if channel == nil {
					continue
				}
				channelID := strings.TrimSpace(channel.Id)
				if channelID == "" {
					continue
				}
				channelIDsByModel[modelName] = append(channelIDsByModel[modelName], channelID)
				channelIDSetByModel[modelName][channelID] = struct{}{}
				if mapping := model.CacheGetGroupModelMapping(userGroup, modelName, channelID); len(mapping) > 0 {
					if upstream := strings.TrimSpace(mapping[modelName]); upstream != "" {
						testModelCandidatesByModel[modelName] = append(testModelCandidatesByModel[modelName], upstream)
					}
				}
				if _, ok := seenChannelIDs[channelID]; !ok {
					seenChannelIDs[channelID] = struct{}{}
					channelIDs = append(channelIDs, channelID)
				}
			}
		}
	}
	personalChannelIDsByModel := make(map[string][]string)
	for _, connection := range personalConnections {
		if connection.Status != model.PersonalChannelStatusEnabled {
			continue
		}
		channelID := model.PersonalChannelIDPrefix + connection.Id
		for _, modelName := range connection.Models {
			modelName = strings.TrimSpace(modelName)
			if modelName == "" {
				continue
			}
			personalChannelIDsByModel[modelName] = append(personalChannelIDsByModel[modelName], channelID)
			if _, exists := seenChannelIDs[channelID]; !exists {
				seenChannelIDs[channelID] = struct{}{}
				channelIDs = append(channelIDs, channelID)
			}
		}
	}
	for modelName, ids := range personalChannelIDsByModel {
		channelIDsByModel[modelName] = model.NormalizeChannelModelIDsPreserveOrder(append(channelIDsByModel[modelName], ids...))
		if channelIDSetByModel[modelName] == nil {
			channelIDSetByModel[modelName] = make(map[string]struct{})
		}
		for _, channelID := range ids {
			channelIDSetByModel[modelName][channelID] = struct{}{}
		}
	}

	testModelNames := make([]string, 0, len(modelNames))
	for _, modelName := range modelNames {
		testModelNames = append(testModelNames, testModelCandidatesByModel[modelName]...)
	}
	testModelNames = model.NormalizeChannelModelIDsPreserveOrder(testModelNames)
	nowTs := helper.GetTimestamp()
	trafficRows, err := loadUserModelStatusTrafficRows(
		channelIDs,
		testModelNames,
		healthtrend.WindowStart(nowTs),
	)
	if err != nil {
		return UserModelStatusPayload{}, err
	}
	probeRowsByChannel := make(map[string][]model.ChannelProbeObservation)
	if model.DB.Migrator().HasTable(&model.ChannelProbeObservation{}) && len(channelIDs) > 0 {
		probeRows := make([]model.ChannelProbeObservation, 0)
		if err := model.DB.Where("channel_id IN ? AND bucket_start >= ? AND bucket_start <= ?", channelIDs, healthtrend.WindowStart(nowTs), nowTs).
			Order("bucket_start asc, channel_id asc").Find(&probeRows).Error; err != nil {
			return UserModelStatusPayload{}, err
		}
		for _, row := range probeRows {
			probeRowsByChannel[row.ChannelID] = append(probeRowsByChannel[row.ChannelID], row)
		}
	}
	missingUpstreamByModel := make(map[string]map[string]struct{})
	if model.DB.Migrator().HasTable(&model.ChannelModelAvailability{}) && len(channelIDs) > 0 {
		missingRows := make([]model.ChannelModelAvailability, 0)
		if err := model.DB.Where("channel_id IN ? AND state = ?", channelIDs, model.ChannelModelAvailabilityMissing).Find(&missingRows).Error; err != nil {
			return UserModelStatusPayload{}, err
		}
		for _, row := range missingRows {
			if missingUpstreamByModel[row.Model] == nil {
				missingUpstreamByModel[row.Model] = make(map[string]struct{})
			}
			missingUpstreamByModel[row.Model][row.ChannelID] = struct{}{}
		}
	}

	items := make([]UserModelStatusItem, 0, len(modelNames))
	for _, modelName := range modelNames {
		testedChannels := make(map[string]struct{})
		testedEndpoints := make(map[string]struct{})
		// Reuse the same normalized (deduped, order-preserving) channel id list
		// for both the count and the exposed list so they never disagree. The
		// list lets the frontend deep-link from a model to its channels.
		modelChannelIDs := model.NormalizeChannelModelIDsPreserveOrder(channelIDsByModel[modelName])
		item := UserModelStatusItem{
			Model:              modelName,
			Provider:           model.ResolveProviderFromModelMap(providerByModel, modelName),
			Tags:               tagsByModel[modelName],
			SupportedEndpoints: sortModelEndpoints(endpointsByModel[modelName]),
			LifecycleStatus:    lifecycleByModel[modelName],
			AvailabilityStatus: userModelAvailabilityNoChannel,
			ChannelCount:       len(modelChannelIDs),
			ChannelIDs:         modelChannelIDs,
			HealthLevel:        userModelHealthLevelUnknown,
			HealthSource:       "none",
			ObservationState:   userModelObservationNone,
			RuntimeFaults:      runtimeFaultsByModel[modelName],
			HealthPoints:       []UserModelStatusPoint{},
		}
		item.RuntimeFaultCount = len(item.RuntimeFaults)
		if item.ChannelCount > 0 {
			if len(item.SupportedEndpoints) == 0 {
				item.AvailabilityStatus = userModelAvailabilityNoEndpoint
			} else {
				item.AvailabilityStatus = userModelAvailabilityAvailable
			}
		}
		candidateSet := make(map[string]struct{})
		for _, candidate := range model.NormalizeChannelModelIDsPreserveOrder(testModelCandidatesByModel[modelName]) {
			candidateSet[candidate] = struct{}{}
		}
		missingChannels := make(map[string]struct{})
		for candidate := range candidateSet {
			for channelID := range missingUpstreamByModel[candidate] {
				if _, linked := channelIDSetByModel[modelName][channelID]; linked {
					missingChannels[channelID] = struct{}{}
				}
			}
		}
		item.MissingUpstreamChannelCount = len(missingChannels)
		trafficByChannelBucket := make(map[string]healthtrend.Aggregate)
		for _, row := range trafficRows {
			channelID := strings.TrimSpace(row.ChannelID)
			if _, ok := channelIDSetByModel[modelName][channelID]; !ok {
				continue
			}
			matched := false
			for _, candidate := range []string{row.RequestModelName, row.ActualModelName, row.ModelName} {
				if _, ok := candidateSet[strings.TrimSpace(candidate)]; ok {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			if channelID != "" && row.SuccessCount+row.FailureCount > 0 {
				testedChannels[channelID] = struct{}{}
			}
			key := channelID + "::" + strconv.FormatInt(row.BucketStart, 10)
			aggregate := trafficByChannelBucket[key]
			aggregate.BucketStart = row.BucketStart
			aggregate.SuccessCount += row.SuccessCount
			aggregate.FailureCount += row.FailureCount
			aggregate.LatencyTotal += row.LatencyTotal
			aggregate.LatencyCount += row.LatencyCount
			aggregate.Source = "traffic"
			if row.LastObservedAt > aggregate.LastObservedAt {
				aggregate.LastObservedAt = row.LastObservedAt
			}
			trafficByChannelBucket[key] = aggregate
		}
		modelAggregatesByBucket := make(map[int64]healthtrend.Aggregate)
		for key, aggregate := range trafficByChannelBucket {
			parts := strings.SplitN(key, "::", 2)
			channelID := parts[0]
			_ = channelID
			combined := modelAggregatesByBucket[aggregate.BucketStart]
			combined.BucketStart = aggregate.BucketStart
			combined.SuccessCount += aggregate.SuccessCount
			combined.FailureCount += aggregate.FailureCount
			combined.LatencyTotal += aggregate.LatencyTotal
			combined.LatencyCount += aggregate.LatencyCount
			combined.LastObservedAt = max(combined.LastObservedAt, aggregate.LastObservedAt)
			combined.Source = "traffic"
			modelAggregatesByBucket[aggregate.BucketStart] = combined
			if aggregate.SuccessCount+aggregate.FailureCount > 0 {
				testedChannels[channelID] = struct{}{}
			}
		}
		probeSuccess, probeFailure := 0, 0
		for channelID := range channelIDSetByModel[modelName] {
			trafficBuckets := make(map[int64]struct{})
			for key, aggregate := range trafficByChannelBucket {
				if strings.HasPrefix(key, channelID+"::") && aggregate.SuccessCount+aggregate.FailureCount > 0 {
					trafficBuckets[aggregate.BucketStart] = struct{}{}
				}
			}
			for _, probe := range probeRowsByChannel[channelID] {
				if _, upstreamModelMissing := missingChannels[channelID]; upstreamModelMissing {
					continue
				}
				if probe.CompletedAt <= 0 || probe.CompletedAt < nowTs-userModelStatusFreshnessSeconds {
					continue
				}
				if _, hasTraffic := trafficBuckets[probe.BucketStart]; hasTraffic {
					aggregate := modelAggregatesByBucket[probe.BucketStart]
					aggregate.BucketStart = probe.BucketStart
					aggregate.Source = "mixed"
					aggregate.ProbeCount++
					if probe.State == model.ChannelProbeObservationSuccess {
						aggregate.ProbeSuccess++
					}
					if probe.State == model.ChannelProbeObservationFailure {
						aggregate.ProbeFailure++
					}
					if probe.State == model.ChannelProbeObservationMissed {
						aggregate.ProbeMissed++
					}
					modelAggregatesByBucket[probe.BucketStart] = aggregate
					continue
				}
				aggregate := modelAggregatesByBucket[probe.BucketStart]
				aggregate.BucketStart = probe.BucketStart
				aggregate.Source = "probe"
				aggregate.ProbeCount++
				if probe.State == model.ChannelProbeObservationSuccess {
					aggregate.SuccessCount++
					aggregate.ProbeSuccess++
					probeSuccess++
				}
				if probe.State == model.ChannelProbeObservationFailure {
					aggregate.FailureCount++
					aggregate.ProbeFailure++
					probeFailure++
				}
				if probe.State == model.ChannelProbeObservationMissed {
					aggregate.ProbeMissed++
				}
				if probe.CompletedAt > aggregate.LastObservedAt {
					aggregate.LastObservedAt = probe.CompletedAt
				}
				modelAggregatesByBucket[probe.BucketStart] = aggregate
				testedChannels[channelID] = struct{}{}
				if probe.Endpoint != "" {
					testedEndpoints[probe.Endpoint] = struct{}{}
				}
			}
		}
		modelAggregates := make([]healthtrend.Aggregate, 0, len(modelAggregatesByBucket))
		for _, aggregate := range modelAggregatesByBucket {
			modelAggregates = append(modelAggregates, aggregate)
		}
		item.HealthPoints = healthtrend.BuildPoints(nowTs, modelAggregates)
		healthSummary := healthtrend.Summarize(item.HealthPoints)
		if healthSummary.TotalCount > 0 || probeSuccess+probeFailure > 0 {
			item.HealthSource = "probe"
			for _, point := range item.HealthPoints {
				if point.Source == "traffic" {
					item.HealthSource = "traffic"
				}
				if point.Source == "mixed" {
					item.HealthSource = "mixed"
				}
			}
			item.SupportedCount = int(healthSummary.SuccessCount)
			item.UnsupportedCount = int(healthSummary.FailureCount)
			item.AvgLatencyMs = healthSummary.AvgLatencyMs
			item.LastSignalAt = healthSummary.LastObservedAt
		}
		item.TestedChannelCount = len(testedChannels)
		item.TestedEndpointCount = len(testedEndpoints)
		calcUserModelStatus(&item)
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].HealthScore != items[j].HealthScore {
			return items[i].HealthScore > items[j].HealthScore
		}
		if items[i].ChannelCount != items[j].ChannelCount {
			return items[i].ChannelCount > items[j].ChannelCount
		}
		return items[i].Model < items[j].Model
	})

	summary := UserModelStatusSummary{ModelCount: len(items)}
	passRateTotal := 0.0
	latencyTotal := int64(0)
	latencyCount := int64(0)
	for _, item := range items {
		passRateTotal += item.PassRate
		if item.AvgLatencyMs > 0 {
			latencyTotal += item.AvgLatencyMs
			latencyCount++
		}
		switch item.HealthLevel {
		case userModelHealthLevelHealthy:
			summary.HealthyModelCount++
		case userModelHealthLevelWarning:
			summary.WarningModelCount++
		case userModelHealthLevelCritical:
			summary.CriticalModelCount++
		default:
			summary.UnknownModelCount++
		}
	}
	if len(items) > 0 {
		summary.AvgPassRate = passRateTotal / float64(len(items))
	}
	if latencyCount > 0 {
		summary.AvgLatencyMs = latencyTotal / latencyCount
	}

	return UserModelStatusPayload{
		Group:       resolved.PrimaryGroup,
		Summary:     summary,
		Models:      items,
		GeneratedAt: helper.GetTimestamp(),
	}, nil
}

func DashboardListModels(c *gin.Context) {
	// optional filter: channel name, case-insensitive
	channelFilter := strings.ToLower(strings.TrimSpace(c.Query("channel")))
	providerFilter := commonutils.NormalizeProvider(c.Query("provider"))
	channelModelMap := buildDashboardChannelModelMap()

	// Keep the established map-shaped payload and include metadata for the admin UI.
	metaList := make([]gin.H, 0, len(channelModelMap))
	filteredMap := make(map[int][]string, len(channelModelMap))
	for id, models := range channelModelMap {
		name := ""
		if id >= 0 && id < len(relaychannel.ChannelProtocolNames) {
			name = relaychannel.ChannelProtocolNames[id]
		}
		filteredModels := filterModelsByProvider(models, providerFilter)
		metaList = append(metaList, gin.H{
			"id":     id,
			"name":   name,
			"models": filteredModels,
		})
		// if channel is specified and matches, short-circuit with filtered payload
		if channelFilter != "" && strings.ToLower(name) == channelFilter {
			c.JSON(http.StatusOK, gin.H{
				"success": true,
				"message": "",
				"channel": name,
				"id":      id,
				"data":    filteredModels,
				"meta": gin.H{
					"id":     id,
					"name":   name,
					"models": filteredModels,
				},
			})
			return
		}
		filteredMap[id] = filteredModels
	}

	if channelFilter != "" {
		// channel specified but not found
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("channel '%s' not found", channelFilter),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    filteredMap,
		"meta":    metaList,
	})
}

func ListModels(c *gin.Context) {
	availableOpenAIModels, _, err := buildOpenAIModelsForRequest(c)
	if err != nil {
		logger.Errorf(ginRequestContext(c), "[ListModels] failed user=%s token_id=%s request_model=%s available_models=%q err=%v",
			c.GetString(ctxkey.Id),
			c.GetString(ctxkey.TokenId),
			c.GetString(ctxkey.RequestModel),
			c.GetString(ctxkey.AvailableModels),
			err,
		)
		errorBody := relaymodel.Error{
			Message: err.Error(),
			Type:    "invalid_request_error",
			Param:   "group_models.provider",
			Code:    "provider_mapping_missing",
		}
		c.JSON(http.StatusBadRequest, gin.H{
			"error": errorBody,
		})
		return
	}
	c.JSON(200, gin.H{
		"object": "list",
		"data":   availableOpenAIModels,
	})
}

func RetrieveModel(c *gin.Context) {
	modelId := c.Param("model")
	_, modelMap, err := buildOpenAIModelsForRequest(c)
	if err != nil {
		logger.Errorf(ginRequestContext(c), "[RetrieveModel] failed user=%s token_id=%s model=%s available_models=%q err=%v",
			c.GetString(ctxkey.Id),
			c.GetString(ctxkey.TokenId),
			modelId,
			c.GetString(ctxkey.AvailableModels),
			err,
		)
		errorBody := relaymodel.Error{
			Message: err.Error(),
			Type:    "invalid_request_error",
			Param:   "group_models.provider",
			Code:    "provider_mapping_missing",
		}
		c.JSON(http.StatusBadRequest, gin.H{
			"error": errorBody,
		})
		return
	}
	if item, ok := modelMap[modelId]; ok {
		c.JSON(200, item)
		return
	}
	Error := relaymodel.Error{
		Message: fmt.Sprintf("The model '%s' does not exist", modelId),
		Type:    "invalid_request_error",
		Param:   "model",
		Code:    "model_not_found",
	}
	c.JSON(200, gin.H{
		"error": Error,
	})
}

func GetUserAvailableModels(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.GetString(ctxkey.Id)
	payload, err := model.BuildUserEntitlementModels(ctx, id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	payload, err = model.MergePersonalChannelModelsIntoEntitlements(id, payload)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	// optional filter by provider (channel) name, case-insensitive
	urlValues := c.Request.URL.Query()
	_, providerSpecified := urlValues["provider"]
	provider := strings.ToLower(strings.TrimSpace(urlValues.Get("provider")))
	if !providerSpecified {
		enabled, err := model.PersonalDefaultGroupEnabled(id)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success":                        true,
			"message":                        "",
			"data":                           payload.Models,
			"items":                          payload.Items,
			"sources":                        payload.Sources,
			"personal_default_group_enabled": enabled,
		})
		return
	}

	filtered := make([]string, 0)
	for _, item := range payload.Items {
		modelName := strings.TrimSpace(item.Model)
		for _, source := range item.Sources {
			if source.SourceType == model.PersonalChannelSourceType && provider == model.PersonalChannelSourceType {
				filtered = append(filtered, modelName)
				break
			}
			ch, err := model.GetTopChannelByModel(source.GroupID, modelName)
			if err != nil {
				continue
			}
			name := ch.GetProtocol()
			if strings.ToLower(name) == provider && modelBelongsToProvider(provider, modelName) {
				filtered = append(filtered, modelName)
				break
			}
			// If the channel protocol is configured as generic OpenAI,
			// still allow provider classification by model name.
			if modelBelongsToProvider(provider, modelName) {
				filtered = append(filtered, modelName)
				break
			}
		}
	}
	if len(filtered) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("provider '%s' not found or has no available models", provider),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "",
		"provider": provider,
		"data":     filtered,
	})
}

func GetUserModelStatus(c *gin.Context) {
	getModelStatus(c, false)
}

func GetAdminModelStatus(c *gin.Context) {
	getModelStatus(c, true)
}

func getModelStatus(c *gin.Context, includeChannelDetails bool) {
	payload, err := buildUserModelStatusPayload(c)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if !includeChannelDetails {
		for i := range payload.Models {
			payload.Models[i].ChannelIDs = nil
			payload.Models[i].RuntimeFaults = nil
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    payload,
	})
}
