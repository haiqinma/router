package billing

import (
	"math"
	"strings"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
)

const (
	PricingDecisionReasonOfficialAnchor = "official_anchor"
	PricingDecisionReasonCostFloor      = "cost_floor"
)

type PricingPolicy struct {
	TargetMargin float64 `json:"target_margin"`
	RiskBuffer   float64 `json:"risk_buffer"`
}

type MoneyAmount struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

type PricingDecisionInput struct {
	OfficialAnchor  MoneyAmount   `json:"official_anchor"`
	CurrentCharge   MoneyAmount   `json:"current_charge"`
	ProcurementCost MoneyAmount   `json:"procurement_cost"`
	Policy          PricingPolicy `json:"policy"`
}

type PricingDecision struct {
	OfficialAnchor MoneyAmount   `json:"official_anchor"`
	OfficialSell   MoneyAmount   `json:"official_sell"`
	CostFloor      MoneyAmount   `json:"cost_floor"`
	SelectedSell   MoneyAmount   `json:"selected_sell"`
	SelectedCharge MoneyAmount   `json:"selected_charge"`
	Reason         string        `json:"reason"`
	Policy         PricingPolicy `json:"policy"`
}

func CurrentPricingPolicy() PricingPolicy {
	return PricingPolicy{
		TargetMargin: config.BillingTargetMargin,
		RiskBuffer:   config.BillingRiskBuffer,
	}
}

func NormalizePricingPolicy(policy PricingPolicy) PricingPolicy {
	if policy.TargetMargin < 0 {
		policy.TargetMargin = 0
	}
	if policy.TargetMargin >= 0.95 {
		policy.TargetMargin = 0.95
	}
	if policy.RiskBuffer < 0 {
		policy.RiskBuffer = 0
	}
	return policy
}

func DecidePricing(input PricingDecisionInput) PricingDecision {
	policy := NormalizePricingPolicy(input.Policy)
	anchorAmount := convertBillingAmountToBaseAmount(input.OfficialAnchor.Amount, strings.TrimSpace(input.OfficialAnchor.Currency))
	anchorSellAmount := anchorAmount
	costFloorAmount := 0.0
	// Local purchases are in CNY. Cached service quotes are already in YYC.
	// Compare in CNY, but keep the original YYC floor for the final rounding.
	var floorYYC float64
	if input.ProcurementCost.Amount > 0 {
		floor := input.ProcurementCost.Amount * (1 + policy.RiskBuffer) / (1 - policy.TargetMargin)
		switch strings.ToUpper(strings.TrimSpace(input.ProcurementCost.Currency)) {
		case model.BillingCurrencyCodeCNY:
			costFloorAmount = floor
		case model.BillingCurrencyCodeYYC:
			floorYYC = floor
			costFloorAmount = convertChargeAmountToBaseAmount(floor)
		}
	}
	selectedSellAmount := anchorSellAmount
	selectedCharge := input.CurrentCharge
	reason := PricingDecisionReasonOfficialAnchor
	if costFloorAmount > selectedSellAmount {
		selectedSellAmount = costFloorAmount
		if floorYYC > 0 {
			selectedCharge = MoneyAmount{Amount: math.Ceil(floorYYC), Currency: model.BillingCurrencyCodeYYC}
		} else {
			selectedCharge = MoneyAmount{Amount: float64(chargeAmountFromMoneyCeil(selectedSellAmount, model.BillingCurrencyCodeCNY)), Currency: model.BillingCurrencyCodeYYC}
		}
		reason = PricingDecisionReasonCostFloor
	}
	return PricingDecision{
		OfficialAnchor: MoneyAmount{Amount: anchorAmount, Currency: model.BillingCurrencyCodeCNY},
		OfficialSell:   MoneyAmount{Amount: anchorSellAmount, Currency: model.BillingCurrencyCodeCNY},
		CostFloor:      MoneyAmount{Amount: costFloorAmount, Currency: model.BillingCurrencyCodeCNY},
		SelectedSell:   MoneyAmount{Amount: selectedSellAmount, Currency: model.BillingCurrencyCodeCNY},
		SelectedCharge: selectedCharge,
		Reason:         reason,
		Policy:         policy,
	}
}

func chargeAmountFromMoneyCeil(amount float64, currency string) int64 {
	if amount <= 0 {
		return 0
	}
	rate, err := model.GetBillingCurrencyChargeRate(currency)
	if err != nil || rate <= 0 {
		return 0
	}
	return int64(math.Ceil(amount * rate))
}
