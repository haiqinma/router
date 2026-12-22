package model

import (
	"encoding/json"
	"fmt"
	"strings"

	"golang.org/x/net/http/httpguts"

	"github.com/yeying-community/router/common/helper"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/relaymode"
	"gorm.io/gorm"
)

const (
	ChannelModelEndpointsTableName = "channel_model_endpoints"

	ChannelEndpointAdapterChatCompletions = "chat_completions"
	ChannelEndpointAdapterMessages        = "messages"
	ChannelEndpointAdapterResponses       = "responses"
	ChannelEndpointAdapterEmbeddings      = "embeddings"
	ChannelEndpointAdapterGeminiContent   = "gemini_generate_content"
)

const (
	ChannelEndpointAuthModeBearer    = "bearer"
	ChannelEndpointAuthModeXAPIKey   = "x-api-key"
	ChannelEndpointAuthModeAPIKey    = "api-key"
	ChannelEndpointAuthModeGoogleKey = "x-goog-api-key"
	ChannelEndpointAuthModeNone      = "none"
)

type ChannelModelEndpoint struct {
	ChannelId      string `json:"channel_id" gorm:"primaryKey;type:varchar(64);index"`
	Model          string `json:"model" gorm:"primaryKey;type:varchar(255)"`
	Endpoint       string `json:"endpoint" gorm:"primaryKey;type:varchar(255)"`
	BaseURL        string `json:"base_url,omitempty" gorm:"column:base_url;type:text"`
	Adapter        string `json:"adapter,omitempty" gorm:"column:adapter;type:varchar(64);not null"`
	UpstreamPath   string `json:"upstream_path,omitempty" gorm:"column:upstream_path;type:text;default:''"`
	AuthMode       string `json:"auth_mode,omitempty" gorm:"column:auth_mode;type:varchar(64);default:''"`
	HeadersJSON    string `json:"headers,omitempty" gorm:"column:headers_json;type:text;default:''"`
	ParametersJSON string `json:"parameters,omitempty" gorm:"column:parameters_json;type:text;default:''"`
	Enabled        bool   `json:"enabled" gorm:"not null;index"`
	UpdatedAt      int64  `json:"updated_at" gorm:"bigint"`
	DisabledReason string `json:"disabled_reason,omitempty" gorm:"type:text"`
	DisabledAt     int64  `json:"disabled_at,omitempty" gorm:"bigint;index"`
	DisabledBy     string `json:"disabled_by,omitempty" gorm:"type:varchar(64);default:'';index"`
}

func NormalizeChannelEndpointAdapter(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func IsChannelEndpointAdapter(value string) bool {
	switch NormalizeChannelEndpointAdapter(value) {
	case ChannelEndpointAdapterChatCompletions,
		ChannelEndpointAdapterMessages,
		ChannelEndpointAdapterResponses,
		ChannelEndpointAdapterEmbeddings,
		ChannelEndpointAdapterGeminiContent:
		return true
	default:
		_, ok := relaychannel.NativeEndpointAdapterProtocol(value)
		return ok
	}
}

func ValidateChannelModelEndpointBinding(row ChannelModelEndpoint) error {
	adapter := NormalizeChannelEndpointAdapter(row.Adapter)
	if !IsChannelEndpointAdapter(adapter) {
		return fmt.Errorf("unsupported channel endpoint adapter %q", adapter)
	}
	if path := strings.TrimSpace(row.UpstreamPath); path != "" && (!strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//")) {
		return fmt.Errorf("upstream path must be relative to its base URL and start with '/'")
	}
	if adapter == "awsclaude" || adapter == "xunfei" {
		if strings.TrimSpace(row.UpstreamPath) != "" || strings.TrimSpace(row.AuthMode) != "" || strings.TrimSpace(row.HeadersJSON) != "" {
			return fmt.Errorf("endpoint adapter %q uses its own transport and does not support HTTP path, auth or header overrides", adapter)
		}
	}
	if authMode := strings.TrimSpace(strings.ToLower(row.AuthMode)); authMode != "" {
		switch authMode {
		case ChannelEndpointAuthModeBearer, ChannelEndpointAuthModeXAPIKey,
			ChannelEndpointAuthModeAPIKey, ChannelEndpointAuthModeGoogleKey,
			ChannelEndpointAuthModeNone:
		default:
			return fmt.Errorf("unsupported endpoint auth mode %q", authMode)
		}
	}
	{
		expected := map[string]string{
			ChannelEndpointAdapterChatCompletions: ChannelModelEndpointChat,
			ChannelEndpointAdapterMessages:        ChannelModelEndpointMessages,
			ChannelEndpointAdapterResponses:       ChannelModelEndpointResponses,
			ChannelEndpointAdapterEmbeddings:      ChannelModelEndpointEmbeddings,
			ChannelEndpointAdapterGeminiContent:   ChannelModelEndpointChat,
		}
		if endpoint, ok := expected[adapter]; ok && NormalizeRequestedChannelModelEndpoint(row.Endpoint) != endpoint {
			return fmt.Errorf("endpoint adapter %q cannot be bound to endpoint %q", adapter, row.Endpoint)
		}
	}
	if _, err := ParseChannelEndpointHeaders(row.HeadersJSON); err != nil {
		return err
	}
	_, err := ParseChannelEndpointParameters(row.ParametersJSON)
	return err
}

// ParseChannelEndpointHeaders is shared by configuration validation and request
// execution so persisted invalid data cannot bypass the HTTP header rules.
func ParseChannelEndpointHeaders(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("endpoint headers must be a JSON object with string values: %w", err)
	}
	if values == nil {
		return nil, fmt.Errorf("endpoint headers must be a JSON object")
	}
	headers := make(map[string]string, len(values))
	seen := make(map[string]bool, len(values))
	for key, rawValue := range values {
		value, ok := rawValue.(string)
		if !ok {
			return nil, fmt.Errorf("endpoint header %q must have a string value", key)
		}
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, fmt.Errorf("invalid endpoint header %q", key)
		}
		lowerKey := strings.ToLower(key)
		if seen[lowerKey] {
			return nil, fmt.Errorf("duplicate endpoint header %q", key)
		}
		seen[lowerKey] = true
		headers[key] = value
		switch lowerKey {
		case "authorization", "proxy-authorization", "api-key", "x-api-key", "x-goog-api-key":
			return nil, fmt.Errorf("endpoint headers cannot contain credential header %q", key)
		case "host", "content-type", "accept", "content-length", "transfer-encoding",
			"connection", "proxy-connection", "keep-alive", "trailer", "te", "upgrade":
			return nil, fmt.Errorf("endpoint headers cannot override transport header %q", key)
		}
	}
	return headers, nil
}

func ParseChannelEndpointParameters(raw string) (map[string]json.RawMessage, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var parameters map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &parameters); err != nil {
		return nil, fmt.Errorf("endpoint parameters must be a JSON object: %w", err)
	}
	if parameters == nil {
		return nil, fmt.Errorf("endpoint parameters must be a JSON object")
	}
	for key := range parameters {
		if key == "" || key != strings.TrimSpace(key) {
			return nil, fmt.Errorf("invalid endpoint parameter name %q", key)
		}
		switch strings.ToLower(key) {
		case "model", "stream", "stream_options":
			return nil, fmt.Errorf("endpoint parameters cannot override Router-controlled field %q", key)
		}
	}
	return parameters, nil
}

func IsChannelModelEndpointRouteSupportedWithBinding(modelType, endpoint string, binding ChannelModelEndpoint) bool {
	adapter := NormalizeChannelEndpointAdapter(binding.Adapter)
	if NormalizeRequestedChannelModelEndpoint(binding.Endpoint) != NormalizeRequestedChannelModelEndpoint(endpoint) ||
		ValidateChannelModelEndpointBinding(binding) != nil {
		return false
	}
	if protocol, ok := relaychannel.NativeEndpointAdapterProtocol(adapter); ok {
		return IsChannelModelEndpointRouteSupported(protocol, modelType, endpoint)
	}
	// The binding determines the wire adapter. Model type restrictions still
	// apply, including the distinction between text, audio and embedding models.
	return isChannelModelEndpointTypeSupported(modelType, NormalizeRequestedChannelModelEndpoint(endpoint))
}

func normalizeChannelModelEndpointBinding(row ChannelModelEndpoint, channelID string, updatedAt int64) ChannelModelEndpoint {
	if strings.TrimSpace(channelID) != "" {
		row.ChannelId = channelID
	} else {
		row.ChannelId = strings.TrimSpace(row.ChannelId)
	}
	row.Model = strings.TrimSpace(row.Model)
	row.Endpoint = NormalizeRequestedChannelModelEndpoint(row.Endpoint)
	row.BaseURL = normalizeConfiguredBaseURL(row.BaseURL)
	row.Adapter = NormalizeChannelEndpointAdapter(row.Adapter)
	row.UpstreamPath = strings.TrimSpace(row.UpstreamPath)
	row.AuthMode = strings.TrimSpace(strings.ToLower(row.AuthMode))
	row.HeadersJSON = strings.TrimSpace(row.HeadersJSON)
	row.ParametersJSON = strings.TrimSpace(row.ParametersJSON)
	if updatedAt > 0 {
		row.UpdatedAt = updatedAt
	}
	return row
}

func (ChannelModelEndpoint) TableName() string {
	return ChannelModelEndpointsTableName
}

func NormalizeRequestedChannelModelEndpoint(path string) string {
	normalizedPath := relaymode.NormalizePath(strings.TrimSpace(path))
	switch {
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointChat):
		return ChannelModelEndpointChat
	case strings.HasPrefix(normalizedPath, "/v1/messages"):
		return ChannelModelEndpointMessages
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointResponses):
		return ChannelModelEndpointResponses
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointRealtime):
		return ChannelModelEndpointRealtime
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointBatches):
		return ChannelModelEndpointBatches
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointEmbeddings):
		return ChannelModelEndpointEmbeddings
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointImageEdit):
		return ChannelModelEndpointImageEdit
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointImages):
		return ChannelModelEndpointImages
	case strings.HasPrefix(normalizedPath, "/v1/audio/"):
		return ChannelModelEndpointAudio
	case strings.HasPrefix(normalizedPath, ChannelModelEndpointVideos):
		return ChannelModelEndpointVideos
	default:
		return ""
	}
}

func IsChannelModelEndpointRouteSupported(channelProtocol int, modelType string, endpoint string) bool {
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(endpoint)
	if !isChannelModelEndpointTypeSupported(modelType, normalizedEndpoint) {
		return false
	}
	switch normalizedEndpoint {
	case ChannelModelEndpointMessages:
		return isMessagesEndpointRouteSupported(channelProtocol)
	case ChannelModelEndpointRealtime:
		return isRealtimeEndpointRouteSupported(channelProtocol)
	default:
		return true
	}
}

func isChannelModelEndpointTypeSupported(modelType, normalizedEndpoint string) bool {
	switch normalizeModelType(modelType, "") {
	case ProviderModelTypeImage:
		switch normalizedEndpoint {
		case ChannelModelEndpointImages, ChannelModelEndpointImageEdit, ChannelModelEndpointResponses, ChannelModelEndpointBatches:
			return true
		default:
			return false
		}
	case ProviderModelTypeAudio:
		switch normalizedEndpoint {
		case ChannelModelEndpointAudio, ChannelModelEndpointRealtime:
			return true
		default:
			return false
		}
	case ProviderModelTypeVideo:
		return normalizedEndpoint == ChannelModelEndpointVideos
	case ProviderModelTypeEmbedding:
		return normalizedEndpoint == ChannelModelEndpointEmbeddings
	default:
		switch normalizedEndpoint {
		case ChannelModelEndpointChat, ChannelModelEndpointResponses, ChannelModelEndpointMessages:
			return true
		default:
			return false
		}
	}
}

func isMessagesEndpointRouteSupported(channelProtocol int) bool {
	switch channelProtocol {
	case relaychannel.Anthropic, relaychannel.AwsClaude, relaychannel.DeepSeek, relaychannel.Zhipu, relaychannel.Minimax:
		return true
	default:
		return false
	}
}

func isRealtimeEndpointRouteSupported(channelProtocol int) bool {
	switch channelProtocol {
	case relaychannel.OpenAI, relaychannel.Azure, relaychannel.Ali, relaychannel.Zhipu, relaychannel.VolcEngine:
		return true
	default:
		return false
	}
}

func BuildChannelModelEndpointRowsWithProviderEndpoints(existing []ChannelModelEndpoint, rows []ChannelModel, providerEndpoints map[string][]string, channelProtocol int) []ChannelModelEndpoint {
	normalizedRows := NormalizeChannelModelsPreserveOrder(rows)
	if len(normalizedRows) == 0 {
		return []ChannelModelEndpoint{}
	}
	existingByKey := make(map[string]ChannelModelEndpoint, len(existing))
	for _, row := range existing {
		normalized := normalizeChannelModelEndpointBinding(row, "", 0)
		normalized.DisabledReason = strings.TrimSpace(row.DisabledReason)
		normalized.DisabledBy = strings.TrimSpace(row.DisabledBy)
		if normalized.ChannelId == "" || normalized.Model == "" || normalized.Endpoint == "" {
			continue
		}
		existingByKey[normalized.ChannelId+"::"+normalized.Model+"::"+normalized.Endpoint] = normalized
	}

	result := make([]ChannelModelEndpoint, 0, len(normalizedRows)*2)
	seen := make(map[string]struct{}, len(normalizedRows)*2)
	for _, row := range normalizedRows {
		channelID := strings.TrimSpace(row.ChannelId)
		modelID := strings.TrimSpace(row.Model)
		if channelID == "" || modelID == "" {
			continue
		}
		if !row.Selected {
			continue
		}
		for _, endpoint := range resolveProviderEndpointCandidatesForChannelModel(row, providerEndpoints) {
			normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(endpoint)
			if normalizedEndpoint == "" {
				continue
			}
			key := channelID + "::" + modelID + "::" + normalizedEndpoint
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			item := ChannelModelEndpoint{
				ChannelId: channelID,
				Model:     modelID,
				Endpoint:  normalizedEndpoint,
				BaseURL:   "",
				Enabled:   false,
			}
			if existingRow, ok := existingByKey[key]; ok {
				item.BaseURL = existingRow.BaseURL
				item.Adapter = existingRow.Adapter
				item.UpstreamPath = existingRow.UpstreamPath
				item.AuthMode = existingRow.AuthMode
				item.HeadersJSON = existingRow.HeadersJSON
				item.ParametersJSON = existingRow.ParametersJSON
				item.Enabled = existingRow.Enabled
				item.UpdatedAt = existingRow.UpdatedAt
				item.DisabledReason = existingRow.DisabledReason
				item.DisabledAt = existingRow.DisabledAt
				item.DisabledBy = existingRow.DisabledBy
			}
			if item.Adapter == "" {
				item.Adapter = initialChannelModelEndpointAdapter(channelProtocol, normalizedEndpoint)
			}
			if item.Enabled {
				item.DisabledReason = ""
				item.DisabledAt = 0
				item.DisabledBy = ""
			}
			result = append(result, item)
		}
	}
	return result
}

func MergeChannelModelEndpointListRows(snapshotRows []ChannelModelEndpoint, explicitRows []ChannelModelEndpoint) []ChannelModelEndpoint {
	explicitByKey := make(map[string]ChannelModelEndpoint, len(explicitRows))
	for _, row := range explicitRows {
		normalized := normalizeChannelModelEndpointBinding(row, "", 0)
		normalized.DisabledReason = strings.TrimSpace(row.DisabledReason)
		normalized.DisabledBy = strings.TrimSpace(row.DisabledBy)
		if normalized.ChannelId == "" || normalized.Model == "" || normalized.Endpoint == "" {
			continue
		}
		explicitByKey[normalized.ChannelId+"::"+normalized.Model+"::"+normalized.Endpoint] = normalized
	}
	items := make([]ChannelModelEndpoint, 0, len(snapshotRows))
	for _, row := range snapshotRows {
		normalized := normalizeChannelModelEndpointBinding(row, "", 0)
		if normalized.ChannelId == "" || normalized.Model == "" || normalized.Endpoint == "" {
			continue
		}
		key := normalized.ChannelId + "::" + normalized.Model + "::" + normalized.Endpoint
		if explicitRow, ok := explicitByKey[key]; ok {
			normalized.BaseURL = explicitRow.BaseURL
			normalized.Adapter = explicitRow.Adapter
			normalized.UpstreamPath = explicitRow.UpstreamPath
			normalized.AuthMode = explicitRow.AuthMode
			normalized.HeadersJSON = explicitRow.HeadersJSON
			normalized.ParametersJSON = explicitRow.ParametersJSON
			normalized.Enabled = explicitRow.Enabled
			normalized.UpdatedAt = explicitRow.UpdatedAt
			normalized.DisabledReason = explicitRow.DisabledReason
			normalized.DisabledAt = explicitRow.DisabledAt
			normalized.DisabledBy = explicitRow.DisabledBy
		}
		if normalized.Enabled {
			normalized.DisabledReason = ""
			normalized.DisabledAt = 0
			normalized.DisabledBy = ""
		}
		items = append(items, normalized)
	}
	return items
}

func SyncChannelModelEndpointsWithDB(db *gorm.DB, channelID string, rows []ChannelModel) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return nil
	}
	existingRows, err := listChannelModelEndpointRowsByChannelIDWithDB(db, normalizedChannelID)
	if err != nil {
		return err
	}
	providerEndpoints, err := loadProviderEndpointCandidatesForChannelModelsWithDB(db, rows)
	if err != nil {
		return err
	}
	channelProtocol, err := loadChannelProtocolByChannelIDWithDB(db, normalizedChannelID)
	if err != nil {
		return err
	}
	nextRows := BuildChannelModelEndpointRowsWithProviderEndpoints(existingRows, rows, providerEndpoints, channelProtocol)
	return replaceChannelModelEndpointRowsWithDB(db, normalizedChannelID, nextRows)
}

func ListChannelModelEndpointsByChannelIDWithDB(db *gorm.DB, channelID string, modelName string, endpoint string) ([]ChannelModelEndpoint, error) {
	rows, err := listChannelModelEndpointRowsByChannelIDWithDB(db, channelID)
	if err != nil {
		return nil, err
	}
	return filterChannelModelEndpointRows(rows, modelName, endpoint), nil
}

func ListEnabledChannelModelEndpointsByCandidatesWithDB(db *gorm.DB, channelID string, candidates ...string) ([]ChannelModelEndpoint, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	modelCandidates := NormalizeProviderLookupCandidates(candidates...)
	if normalizedChannelID == "" || len(modelCandidates) == 0 {
		return []ChannelModelEndpoint{}, nil
	}
	rows := make([]ChannelModelEndpoint, 0)
	if err := db.
		Where("channel_id = ? AND enabled = ? AND model IN ?", normalizedChannelID, true, modelCandidates).
		Order("model asc, endpoint asc").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].ChannelId = strings.TrimSpace(rows[i].ChannelId)
		rows[i].Model = strings.TrimSpace(rows[i].Model)
		rows[i].Endpoint = NormalizeRequestedChannelModelEndpoint(rows[i].Endpoint)
	}
	return rows, nil
}

func ListRecentDisabledChannelModelEndpointsWithDB(db *gorm.DB, limit int) ([]ChannelModelEndpoint, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows := make([]ChannelModelEndpoint, 0, limit)
	if err := db.
		Where("enabled = ? AND disabled_at > 0", false).
		Order("disabled_at desc, updated_at desc, channel_id asc, model asc, endpoint asc").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].ChannelId = strings.TrimSpace(rows[i].ChannelId)
		rows[i].Model = strings.TrimSpace(rows[i].Model)
		rows[i].Endpoint = NormalizeRequestedChannelModelEndpoint(rows[i].Endpoint)
		rows[i].DisabledReason = strings.TrimSpace(rows[i].DisabledReason)
		rows[i].DisabledBy = strings.TrimSpace(rows[i].DisabledBy)
	}
	return rows, nil
}

func ListChannelModelEndpointCandidatesByChannelIDWithDB(db *gorm.DB, channelID string, modelName string, endpoint string) ([]ChannelModelEndpoint, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return []ChannelModelEndpoint{}, nil
	}
	explicitRows, err := listChannelModelEndpointRowsByChannelIDWithDB(db, normalizedChannelID)
	if err != nil {
		return nil, err
	}
	configRows, err := listChannelModelRowsByChannelIDWithDB(db, normalizedChannelID)
	if err != nil {
		return nil, err
	}
	providerEndpoints, err := loadProviderEndpointCandidatesForChannelModelsWithDB(db, configRows)
	if err != nil {
		return nil, err
	}
	channelProtocol, err := loadChannelProtocolByChannelIDWithDB(db, normalizedChannelID)
	if err != nil {
		return nil, err
	}
	candidateRows := BuildChannelModelEndpointRowsWithProviderEndpoints(explicitRows, configRows, providerEndpoints, channelProtocol)
	return filterChannelModelEndpointRows(candidateRows, modelName, endpoint), nil
}

func ReplaceChannelModelEndpointsWithDB(db *gorm.DB, channelID string, rows []ChannelModelEndpoint) error {
	if err := replaceChannelModelEndpointRowsWithDB(db, channelID, rows); err != nil {
		return err
	}
	InvalidateChannelCache()
	return nil
}

func buildProviderModelEndpointKey(provider string, modelName string) string {
	normalizedProvider := NormalizeGroupModelProviderValue(provider)
	normalizedModel := strings.TrimSpace(modelName)
	if normalizedProvider == "" || normalizedModel == "" {
		return ""
	}
	return normalizedProvider + "\x00" + normalizedModel
}

func resolveProviderEndpointCandidatesForChannelModel(row ChannelModel, providerEndpoints map[string][]string) []string {
	normalized := row
	normalizeChannelModelRow(&normalized)
	provider := NormalizeGroupModelProviderValue(normalized.Provider)
	if provider != "" && len(providerEndpoints) > 0 {
		for _, modelName := range NormalizeProviderLookupCandidates(normalized.UpstreamModel, normalized.Model) {
			key := buildProviderModelEndpointKey(provider, modelName)
			endpoints, ok := providerEndpoints[key]
			if !ok {
				continue
			}
			return NormalizeProviderModelSupportedEndpointsForModel(normalized.Type, modelName, endpoints)
		}
	}
	return NormalizeChannelModelDirectEndpoints(
		normalized.Type,
		normalized.Endpoints,
		normalized.Endpoint,
	)
}

func loadProviderEndpointCandidatesForChannelModelsWithDB(db *gorm.DB, rows []ChannelModel) (map[string][]string, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	byProvider := make(map[string][]string)
	for _, row := range NormalizeChannelModelsPreserveOrder(rows) {
		provider := NormalizeGroupModelProviderValue(row.Provider)
		if provider == "" {
			continue
		}
		byProvider[provider] = append(byProvider[provider], row.Model, row.UpstreamModel)
	}
	result := make(map[string][]string)
	for provider, modelNames := range byProvider {
		endpointsByModel, err := LoadProviderModelEndpointMapByModelsWithDB(db, provider, modelNames)
		if err != nil {
			return nil, err
		}
		for modelName, endpoints := range endpointsByModel {
			key := buildProviderModelEndpointKey(provider, modelName)
			if key == "" {
				continue
			}
			result[key] = endpoints
		}
	}
	return result, nil
}

func DisableChannelModelRequestEndpointCapabilityWithReason(channelID string, modelName string, requestPath string, reason string, disabledBy string) (bool, error) {
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedModelName := strings.TrimSpace(modelName)
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(requestPath)
	if normalizedChannelID == "" || normalizedModelName == "" || normalizedEndpoint == "" {
		return false, nil
	}

	now := helper.GetTimestamp()
	source := strings.TrimSpace(disabledBy)
	if source == "" {
		source = "runtime"
	}
	result := DB.Model(&ChannelModelEndpoint{}).
		Where("channel_id = ? AND model = ? AND endpoint = ? AND enabled = ?", normalizedChannelID, normalizedModelName, normalizedEndpoint, true).
		Updates(map[string]any{"enabled": false, "updated_at": now, "disabled_by": source, "disabled_at": now, "disabled_reason": strings.TrimSpace(reason)})
	if result.Error != nil || result.RowsAffected == 0 {
		return false, result.Error
	}
	InvalidateChannelCache()
	return true, nil
}

func RestoreRuntimeDisabledChannelModelEndpointCapabilityWithDB(db *gorm.DB, channelID string, modelName string, requestPath string) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedModelName := strings.TrimSpace(modelName)
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(requestPath)
	if normalizedChannelID == "" || normalizedModelName == "" || normalizedEndpoint == "" {
		return false, nil
	}
	result := db.Model(&ChannelModelEndpoint{}).Where("channel_id = ? AND model = ? AND endpoint = ? AND enabled = ?", normalizedChannelID, normalizedModelName, normalizedEndpoint, false).
		Where("disabled_by = ? OR (COALESCE(disabled_by,'') = '' AND (disabled_at > 0 OR COALESCE(disabled_reason,'') <> ''))", "runtime").
		Updates(map[string]any{"enabled": true, "disabled_at": 0, "disabled_reason": "", "disabled_by": "", "updated_at": helper.GetTimestamp()})
	return result.RowsAffected > 0, result.Error
}

func HasChannelModelEndpoint(rows []ChannelModelEndpoint, modelName string, endpoint string) bool {
	normalizedModelName := strings.TrimSpace(modelName)
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(endpoint)
	if normalizedModelName == "" || normalizedEndpoint == "" {
		return false
	}
	for _, row := range rows {
		if normalizedModelName != strings.TrimSpace(row.Model) {
			continue
		}
		if normalizedEndpoint != NormalizeRequestedChannelModelEndpoint(row.Endpoint) {
			continue
		}
		return true
	}
	return false
}

func listChannelModelEndpointRowsByChannelIDWithDB(db *gorm.DB, channelID string) ([]ChannelModelEndpoint, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return []ChannelModelEndpoint{}, nil
	}
	rows := make([]ChannelModelEndpoint, 0)
	if err := db.
		Where("channel_id = ?", normalizedChannelID).
		Order("model asc, endpoint asc").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].ChannelId = strings.TrimSpace(rows[i].ChannelId)
		rows[i].Model = strings.TrimSpace(rows[i].Model)
		rows[i].Endpoint = NormalizeRequestedChannelModelEndpoint(rows[i].Endpoint)
	}
	return rows, nil
}

func filterChannelModelEndpointRows(rows []ChannelModelEndpoint, modelName string, endpoint string) []ChannelModelEndpoint {
	normalizedModelName := strings.TrimSpace(modelName)
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(endpoint)
	if normalizedModelName == "" && normalizedEndpoint == "" {
		return rows
	}
	result := make([]ChannelModelEndpoint, 0, len(rows))
	for _, row := range rows {
		if normalizedModelName != "" && normalizedModelName != strings.TrimSpace(row.Model) {
			continue
		}
		if normalizedEndpoint != "" && normalizedEndpoint != NormalizeRequestedChannelModelEndpoint(row.Endpoint) {
			continue
		}
		result = append(result, row)
	}
	return result
}

func listChannelModelEndpointSupportByChannelIDsWithDB(db *gorm.DB, channelIDs []string, modelName string) (map[string]map[string]bool, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	normalizedChannelIDs := normalizeTrimmedValuesPreserveOrder(channelIDs)
	normalizedModelName := strings.TrimSpace(modelName)
	if len(normalizedChannelIDs) == 0 || normalizedModelName == "" {
		return map[string]map[string]bool{}, nil
	}
	rows := make([]ChannelModelEndpoint, 0)
	if err := db.
		Where("channel_id IN ? AND model = ?", normalizedChannelIDs, normalizedModelName).
		Order("channel_id asc, endpoint asc").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make(map[string]map[string]bool, len(rows))
	for _, row := range rows {
		channelID := strings.TrimSpace(row.ChannelId)
		endpoint := NormalizeRequestedChannelModelEndpoint(row.Endpoint)
		if channelID == "" || endpoint == "" {
			continue
		}
		if _, ok := result[channelID]; !ok {
			result[channelID] = make(map[string]bool)
		}
		result[channelID][endpoint] = row.Enabled
	}
	return result, nil
}

func replaceChannelModelEndpointRowsWithDB(db *gorm.DB, channelID string, rows []ChannelModelEndpoint) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedChannelID == "" {
		return nil
	}
	now := helper.GetTimestamp()
	normalizedRows := make([]ChannelModelEndpoint, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		normalized := normalizeChannelModelEndpointBinding(row, normalizedChannelID, now)
		normalized.DisabledReason = strings.TrimSpace(row.DisabledReason)
		normalized.DisabledAt = row.DisabledAt
		normalized.DisabledBy = strings.TrimSpace(row.DisabledBy)
		if normalized.Adapter == "" {
			protocol, err := loadChannelProtocolByChannelIDWithDB(db, normalizedChannelID)
			if err != nil {
				return err
			}
			normalized.Adapter = initialChannelModelEndpointAdapter(protocol, normalized.Endpoint)
		}
		if err := ValidateChannelModelEndpointBinding(normalized); err != nil {
			return err
		}
		if normalized.Model == "" || normalized.Endpoint == "" {
			continue
		}
		if normalized.Enabled {
			normalized.DisabledReason = ""
			normalized.DisabledAt = 0
			normalized.DisabledBy = ""
		}
		key := normalized.Model + "::" + normalized.Endpoint
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		normalizedRows = append(normalizedRows, normalized)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockChannelRowForUpdateWithDB(tx, normalizedChannelID); err != nil {
			return err
		}
		if err := tx.Where("channel_id = ?", normalizedChannelID).Delete(&ChannelModelEndpoint{}).Error; err != nil {
			return err
		}
		if len(normalizedRows) == 0 {
			return nil
		}
		payloads := make([]map[string]any, 0, len(normalizedRows))
		for _, row := range normalizedRows {
			payloads = append(payloads, map[string]any{
				"channel_id":      row.ChannelId,
				"model":           row.Model,
				"endpoint":        row.Endpoint,
				"base_url":        row.BaseURL,
				"adapter":         row.Adapter,
				"upstream_path":   row.UpstreamPath,
				"auth_mode":       row.AuthMode,
				"headers_json":    row.HeadersJSON,
				"parameters_json": row.ParametersJSON,
				"enabled":         row.Enabled,
				"updated_at":      row.UpdatedAt,
				"disabled_reason": row.DisabledReason,
				"disabled_at":     row.DisabledAt,
				"disabled_by":     row.DisabledBy,
			})
		}
		return tx.Table(ChannelModelEndpointsTableName).Create(&payloads).Error
	})
}

func initialChannelModelEndpointAdapter(protocol int, endpoint string) string {
	adapter := relaychannel.InitialEndpointAdapter(protocol)
	if adapter == "" {
		return ""
	}
	if NormalizeRequestedChannelModelEndpoint(endpoint) == ChannelModelEndpointMessages &&
		!isMessagesEndpointRouteSupported(protocol) {
		return ChannelEndpointAdapterMessages
	}
	return adapter
}

func IsChannelModelRequestEndpointSupportedByEndpointMap(endpointMap map[string]bool, requestPath string) (supported bool, explicit bool) {
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(requestPath)
	if normalizedEndpoint == "" {
		return true, false
	}
	if len(endpointMap) == 0 {
		return false, false
	}
	hasTextEndpoint := false
	for _, endpoint := range []string{
		ChannelModelEndpointChat,
		ChannelModelEndpointResponses,
		ChannelModelEndpointMessages,
	} {
		if _, ok := endpointMap[endpoint]; ok {
			hasTextEndpoint = true
			break
		}
	}
	if normalizedEndpoint == ChannelModelEndpointChat ||
		normalizedEndpoint == ChannelModelEndpointResponses ||
		normalizedEndpoint == ChannelModelEndpointMessages {
		enabled, ok := endpointMap[normalizedEndpoint]
		if ok {
			return enabled, true
		}
		if hasTextEndpoint {
			return false, true
		}
		return false, false
	}
	enabled, ok := endpointMap[normalizedEndpoint]
	if !ok {
		return false, false
	}
	return enabled, true
}
