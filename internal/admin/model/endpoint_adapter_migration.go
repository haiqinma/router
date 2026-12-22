package model

import (
	"encoding/json"
	"fmt"
	"strings"

	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"gorm.io/gorm"
)

// migrateExplicitEndpointAdapters is the only reader of removed adapter names.
// It runs transactionally before the new application starts serving requests.
func migrateExplicitEndpointAdapters(tx *gorm.DB) error {
	const removedProtocol = "gemini-openai-compatible"
	const removedDefaultURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	protocols := make(map[string]string)
	removedChannels := make(map[string]bool)
	if tx.Migrator().HasTable(&PlatformChannel{}) {
		var rows []struct {
			ID       string
			Protocol string
			BaseURL  string
			Config   string
		}
		if err := tx.Model(&PlatformChannel{}).Select("id", "protocol", "base_url", "config").Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			protocol := strings.ToLower(strings.TrimSpace(row.Protocol))
			if protocol == "doubao" {
				protocol = "volcengine"
				if err := tx.Model(&PlatformChannel{}).Where("id = ?", row.ID).UpdateColumn("protocol", protocol).Error; err != nil {
					return err
				}
			}
			if protocol == removedProtocol || protocol == "51" {
				removedChannels[row.ID] = true
				updates := map[string]any{"protocol": "openai"}
				if strings.TrimSpace(row.BaseURL) == "" {
					updates["base_url"] = removedDefaultURL
				}
				var cfg map[string]json.RawMessage
				if strings.TrimSpace(row.Config) != "" {
					if err := json.Unmarshal([]byte(row.Config), &cfg); err != nil {
						return fmt.Errorf("channel %s has invalid connection configuration: %w", row.ID, err)
					}
				}
				if cfg == nil {
					cfg = make(map[string]json.RawMessage)
				}
				var configuredURL string
				if len(cfg["api_base_url"]) > 0 {
					if err := json.Unmarshal(cfg["api_base_url"], &configuredURL); err != nil {
						return err
					}
				}
				if strings.TrimSpace(configuredURL) == "" {
					configuredURL = strings.TrimSpace(row.BaseURL)
					if configuredURL == "" {
						configuredURL = removedDefaultURL
					}
					cfg["api_base_url"], _ = json.Marshal(configuredURL)
				}
				encoded, err := json.Marshal(cfg)
				if err != nil {
					return err
				}
				updates["config"] = string(encoded)
				if err := tx.Model(&PlatformChannel{}).Where("id = ?", row.ID).UpdateColumns(updates).Error; err != nil {
					return err
				}
				protocol = "openai"
			}
			if protocol == "" {
				protocol = "openai"
			}
			protocols[row.ID] = protocol
		}
	}
	for _, table := range []string{PersonalChannelsTableName, PublisherServicesTableName} {
		if !tx.Migrator().HasTable(table) {
			continue
		}
		if err := tx.Table(table).Where("protocol = ?", "doubao").UpdateColumn("protocol", "volcengine").Error; err != nil {
			return err
		}
		if err := tx.Table(table).Where("protocol IN ?", []string{removedProtocol, "51"}).
			UpdateColumns(map[string]any{"protocol": "openai", "base_url": gorm.Expr("CASE WHEN COALESCE(base_url, '') = '' THEN ? ELSE base_url END", removedDefaultURL)}).Error; err != nil {
			return err
		}
	}
	if tx.Migrator().HasTable(&ChannelModelEndpoint{}) {
		var rows []ChannelModelEndpoint
		if err := tx.Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			adapter := NormalizeChannelEndpointAdapter(row.Adapter)
			protocol, ok := protocols[row.ChannelId]
			if !ok {
				// Endpoint records can outlive a deleted channel. They cannot
				// serve requests and no longer have a connection to migrate.
				if err := tx.Where("channel_id = ? AND model = ? AND endpoint = ?", row.ChannelId, row.Model, row.Endpoint).Delete(&ChannelModelEndpoint{}).Error; err != nil {
					return err
				}
				continue
			}
			if adapter != "" && adapter != "legacy" {
				continue
			}
			adapter = relaychannel.InitialEndpointAdapter(relaychannel.TypeByProtocol(protocol))
			if adapter == "" {
				return fmt.Errorf("channel %s has unsupported protocol %q", row.ChannelId, protocol)
			}
			updates := map[string]any{"adapter": adapter}
			if removedChannels[row.ChannelId] && strings.TrimSpace(row.UpstreamPath) == "" {
				updates["upstream_path"] = strings.TrimPrefix(row.Endpoint, "/v1")
			}
			if err := tx.Model(&ChannelModelEndpoint{}).Where("channel_id = ? AND model = ? AND endpoint = ?", row.ChannelId, row.Model, row.Endpoint).UpdateColumns(updates).Error; err != nil {
				return err
			}
		}
	}
	if tx.Migrator().HasTable(&ChannelProtocolCatalog{}) {
		if err := tx.Where("name IN ? OR id = ?", []string{removedProtocol, "doubao"}, 51).Delete(&ChannelProtocolCatalog{}).Error; err != nil {
			return err
		}
	}
	return nil
}
