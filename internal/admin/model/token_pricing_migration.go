package model

import (
	"fmt"
	"math"
	"strings"

	"gorm.io/gorm"
)

// The migration runner wraps conversion and its version record in one transaction.
func migrateTokenPricingPerMillion(tx *gorm.DB) error {
	providers := []ProviderModel{}
	if err := tx.Find(&providers).Error; err != nil {
		return err
	}
	legacyUnits := make(map[string]string, len(providers))
	unitsByModel := make(map[string]map[string]bool, len(providers))
	for _, row := range providers {
		unit := strings.ToLower(strings.TrimSpace(row.PriceUnit))
		if unit == "" {
			unit = legacyModelPriceUnit(ProviderModelTypeFromTags(splitProviderModelTags(row.Tags)), row.Model)
		}
		legacyUnits[row.Provider+"/"+row.Model] = unit
		if unitsByModel[row.Model] == nil {
			unitsByModel[row.Model] = map[string]bool{}
		}
		unitsByModel[row.Model][unit] = true
		if err := migrateTokenPriceRow(tx, &ProviderModel{}, "provider = ? AND model = ?", []any{row.Provider, row.Model}, row.InputPrice, row.OutputPrice, unit); err != nil {
			return err
		}
	}
	channels := []ChannelModel{}
	if err := tx.Find(&channels).Error; err != nil {
		return err
	}
	for _, row := range channels {
		unit := strings.ToLower(strings.TrimSpace(row.PriceUnit))
		if unit == "" {
			unit = legacyUnits[row.Provider+"/"+row.UpstreamModel]
			if unit == "" {
				unit = legacyUnits[row.Provider+"/"+row.Model]
			}
			if unit == "" {
				for _, name := range []string{row.UpstreamModel, row.Model} {
					candidates := unitsByModel[name]
					if len(candidates) > 1 {
						return fmt.Errorf("ambiguous price unit in channel_models channel=%s model=%s upstream=%s", row.ChannelId, row.Model, name)
					}
					for candidate := range candidates {
						unit = candidate
					}
					if unit != "" {
						break
					}
				}
				if unit == "" {
					unit = legacyModelPriceUnit(row.Type, row.Model)
				}
			}
		}
		updates := map[string]any{"price_unit": unit}
		for name, price := range map[string]*float64{"input_price": row.InputPrice, "output_price": row.OutputPrice} {
			if price != nil {
				if !validMigrationPrice(*price) {
					return fmt.Errorf("invalid price in channel_models channel=%s model=%s field=%s", row.ChannelId, row.Model, name)
				}
				input, _, converted := NormalizeTokenPrices(*price, 0, unit)
				if !validMigrationPrice(input) {
					return fmt.Errorf("invalid price in channel_models channel=%s model=%s field=%s", row.ChannelId, row.Model, name)
				}
				updates[name], updates["price_unit"] = input, converted
			}
		}
		if unit == ProviderPriceUnitPer1KTokens {
			updates["price_unit"] = ProviderPriceUnitPer1MTokens
		}
		if _, err := PriceUnitBaseQuantity(unit); err != nil {
			return fmt.Errorf("channel_models channel=%s model=%s: %w", row.ChannelId, row.Model, err)
		}
		if err := tx.Model(&ChannelModel{}).Where("channel_id = ? AND model = ?", row.ChannelId, row.Model).Updates(updates).Error; err != nil {
			return err
		}
	}
	for _, table := range []string{ProviderModelPriceComponentsTableName, ChannelModelPriceComponentsTableName} {
		rows := []struct {
			Provider, ChannelId, Model, Component, Condition, PriceUnit string
			InputPrice, OutputPrice                                     float64
		}{}
		if err := tx.Table(table).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			unit := strings.ToLower(strings.TrimSpace(row.PriceUnit))
			if unit == "" {
				unit = defaultPriceUnitByComponent(row.Component)
				if unit == ProviderPriceUnitPer1MTokens {
					unit = ProviderPriceUnitPer1KTokens
				}
			}
			query := tx.Table(table).Where("model = ? AND component = ? AND condition = ?", row.Model, row.Component, row.Condition)
			if table == ProviderModelPriceComponentsTableName {
				query = query.Where("provider = ?", row.Provider)
			} else {
				query = query.Where("channel_id = ?", row.ChannelId)
			}
			if err := migrateTokenPriceRow(query, nil, "1 = 1", nil, row.InputPrice, row.OutputPrice, unit); err != nil {
				return fmt.Errorf("%s provider=%s channel=%s model=%s component=%s condition=%q: %w", table, row.Provider, row.ChannelId, row.Model, row.Component, row.Condition, err)
			}
		}
	}
	return tx.AutoMigrate(&ProviderModel{}, &ProviderModelPriceComponent{}, &ChannelModelPriceComponent{})
}

func legacyModelPriceUnit(modelType, name string) string {
	unit := defaultPriceUnitByType(modelType, name)
	if unit == ProviderPriceUnitPer1MTokens {
		return ProviderPriceUnitPer1KTokens
	}
	return unit
}

func validMigrationPrice(price float64) bool {
	return price >= 0 && !math.IsNaN(price) && !math.IsInf(price, 0)
}

func migrateTokenPriceRow(tx *gorm.DB, target any, where string, args []any, input, output float64, unit string) error {
	if _, err := PriceUnitBaseQuantity(unit); err != nil {
		return fmt.Errorf("pricing migration %s %v: %w", where, args, err)
	}
	if !validMigrationPrice(input) || !validMigrationPrice(output) {
		return fmt.Errorf("invalid price during pricing migration %s %v", where, args)
	}
	input, output, unit = NormalizeTokenPrices(input, output, unit)
	if !validMigrationPrice(input) || !validMigrationPrice(output) {
		return fmt.Errorf("price overflow during pricing migration %s %v", where, args)
	}
	if target != nil {
		tx = tx.Model(target)
	}
	return tx.Where(where, args...).Updates(map[string]any{"input_price": input, "output_price": output, "price_unit": unit}).Error
}
