package model

import (
	"fmt"
	"math"
	"strings"

	"github.com/shopspring/decimal"
)

// PriceUnitBaseQuantity also reads historical snapshot units. Empty snapshot
// units retain the original per-1K interpretation.
func PriceUnitBaseQuantity(unit string) (float64, error) {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case ProviderPriceUnitPer1MTokens:
		return 1_000_000, nil
	case "", ProviderPriceUnitPer1KTokens, ProviderPriceUnitPer1KChars:
		return 1000, nil
	case ProviderPriceUnitPerImage, ProviderPriceUnitPerVideo, ProviderPriceUnitPerSecond,
		ProviderPriceUnitPerMinute, ProviderPriceUnitPerRequest, ProviderPriceUnitPerTask:
		return 1, nil
	default:
		return 0, fmt.Errorf("unsupported price unit %q", unit)
	}
}

// NormalizeTokenPrices converts explicitly labelled historical catalog prices.
// Management API boundaries reject legacy token price units before normalization.
// Historical snapshots must continue to use PriceUnitBaseQuantity.
func NormalizeTokenPrices(input, output float64, unit string) (float64, float64, string) {
	unit = strings.ToLower(strings.TrimSpace(unit))
	if unit == ProviderPriceUnitPer1KTokens && !math.IsNaN(input) && !math.IsInf(input, 0) && !math.IsNaN(output) && !math.IsInf(output, 0) {
		input, _ = decimal.NewFromFloat(input).Shift(3).Float64()
		output, _ = decimal.NewFromFloat(output).Shift(3).Float64()
		unit = ProviderPriceUnitPer1MTokens
	}
	return input, output, unit
}

func normalizeChannelTokenPrices(row *ChannelModel) {
	if !strings.EqualFold(strings.TrimSpace(row.PriceUnit), ProviderPriceUnitPer1KTokens) {
		return
	}
	if row.InputPrice != nil {
		value, _, _ := NormalizeTokenPrices(*row.InputPrice, 0, row.PriceUnit)
		row.InputPrice = &value
	}
	if row.OutputPrice != nil {
		_, value, _ := NormalizeTokenPrices(0, *row.OutputPrice, row.PriceUnit)
		row.OutputPrice = &value
	}
	row.PriceUnit = ProviderPriceUnitPer1MTokens
}
