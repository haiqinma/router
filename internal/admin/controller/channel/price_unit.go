package channel

import (
	"fmt"
	"strings"

	"github.com/yeying-community/router/internal/admin/model"
)

func validateNewPriceUnit(unit string) error {
	if strings.EqualFold(strings.TrimSpace(unit), model.ProviderPriceUnitPer1KTokens) {
		return fmt.Errorf("Token 价格请使用 per_1m_tokens，输入和输出单价需换算为每百万 Token")
	}
	return nil
}

func validateNewPriceComponents(rows []model.ProviderModelPriceComponentDetail) error {
	for _, row := range rows {
		if err := validateNewPriceUnit(row.PriceUnit); err != nil {
			return err
		}
	}
	return nil
}

func validateNewProviderPrices(rows []model.ProviderModelDetail) error {
	for _, row := range rows {
		if err := validateNewPriceUnit(row.PriceUnit); err != nil {
			return err
		}
		if err := validateNewPriceComponents(row.PriceComponents); err != nil {
			return err
		}
	}
	return nil
}

func validateNewChannelPrices(rows []model.ChannelModel) error {
	for _, row := range rows {
		if err := validateNewPriceUnit(row.PriceUnit); err != nil {
			return err
		}
		if err := validateNewPriceComponents(row.PriceComponents); err != nil {
			return err
		}
	}
	return nil
}
