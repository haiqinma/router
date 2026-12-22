package model

import (
	"strings"

	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"gorm.io/gorm"
)

func migrateProviderSupportedMessagesAdapters(tx *gorm.DB) error {
	if tx == nil || !tx.Migrator().HasTable(&ChannelModelEndpoint{}) ||
		!tx.Migrator().HasTable(&ChannelModel{}) || !tx.Migrator().HasTable(&PlatformChannel{}) ||
		!tx.Migrator().HasTable(&ProviderModel{}) {
		return nil
	}
	var channelRows []struct {
		ID       string
		Protocol string
	}
	if err := tx.Model(&PlatformChannel{}).Select("id", "protocol").Scan(&channelRows).Error; err != nil {
		return err
	}
	protocolByChannel := make(map[string]int, len(channelRows))
	for _, row := range channelRows {
		protocolByChannel[strings.TrimSpace(row.ID)] = relaychannel.TypeByProtocol(row.Protocol)
	}

	var modelRows []ChannelModel
	if err := tx.Find(&modelRows).Error; err != nil {
		return err
	}
	providerByChannelModel := make(map[string]string, len(modelRows))
	modelCandidatesByChannelModel := make(map[string][]string, len(modelRows))
	modelNamesByProvider := make(map[string][]string)
	for _, row := range modelRows {
		channelID := strings.TrimSpace(row.ChannelId)
		modelName := strings.TrimSpace(row.Model)
		provider := NormalizeGroupModelProviderValue(row.Provider)
		if channelID == "" || modelName == "" || provider == "" {
			continue
		}
		key := channelID + "::" + modelName
		providerByChannelModel[key] = provider
		modelCandidatesByChannelModel[key] = NormalizeProviderLookupCandidates(modelName, row.UpstreamModel)
		modelNamesByProvider[provider] = append(modelNamesByProvider[provider], modelName, row.UpstreamModel)
	}
	endpointsByProviderModel := make(map[string]map[string][]string, len(modelNamesByProvider))
	for provider, modelNames := range modelNamesByProvider {
		endpoints, err := LoadProviderModelEndpointMapByModelsWithDB(tx, provider, modelNames)
		if err != nil {
			return err
		}
		endpointsByProviderModel[provider] = endpoints
	}

	var endpointRows []ChannelModelEndpoint
	if err := tx.Find(&endpointRows).Error; err != nil {
		return err
	}
	for _, row := range endpointRows {
		channelID := strings.TrimSpace(row.ChannelId)
		modelName := strings.TrimSpace(row.Model)
		endpoint := NormalizeRequestedChannelModelEndpoint(row.Endpoint)
		if endpoint != ChannelModelEndpointMessages {
			continue
		}
		protocol, exists := protocolByChannel[channelID]
		if !exists || NormalizeChannelEndpointAdapter(row.Adapter) != relaychannel.ProtocolByType(protocol) {
			continue
		}
		modelKey := channelID + "::" + modelName
		provider := providerByChannelModel[modelKey]
		if provider == "" || !providerModelEndpointContains(endpointsByProviderModel[provider], provider, modelCandidatesByChannelModel[modelKey], endpoint) {
			continue
		}
		binding := row
		binding.ChannelId = channelID
		binding.Model = modelName
		binding.Endpoint = endpoint
		if IsChannelModelEndpointRouteSupportedWithBinding(ProviderModelTypeText, endpoint, binding) {
			continue
		}
		if err := tx.Model(&ChannelModelEndpoint{}).
			Where("channel_id = ? AND model = ? AND endpoint = ?", channelID, modelName, endpoint).
			UpdateColumn("adapter", ChannelEndpointAdapterMessages).Error; err != nil {
			return err
		}
	}
	return nil
}

func providerModelEndpointContains(endpointsByModel map[string][]string, provider string, modelCandidates []string, endpoint string) bool {
	for _, candidate := range NormalizeProviderLookupCandidates(modelCandidates...) {
		if endpoints, ok := endpointsByModel[canonicalizeModelNameForProvider(provider, candidate)]; ok {
			for _, supported := range endpoints {
				if NormalizeRequestedChannelModelEndpoint(supported) == endpoint {
					return true
				}
			}
		}
	}
	return false
}
