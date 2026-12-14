package billing

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
)

type BillingSnapshot struct {
	PrechargePolicy         string           `json:"precharge_policy,omitempty"`
	PrechargePolicySource   string           `json:"precharge_policy_source,omitempty"`
	PrechargePolicyVersion  string           `json:"precharge_policy_version,omitempty"`
	PrechargeReservedTokens int64            `json:"precharge_reserved_tokens,omitempty"`
	PriceUnit               string           `json:"price_unit,omitempty"`
	Currency                string           `json:"currency,omitempty"`
	PricingSource           string           `json:"pricing_source,omitempty"`
	UsageSource             string           `json:"usage_source,omitempty"`
	EstimateSource          string           `json:"estimate_source,omitempty"`
	SettlementMode          string           `json:"settlement_mode,omitempty"`
	EffectiveRatio          float64          `json:"effective_ratio,omitempty"`
	GroupChannelRatio       float64          `json:"group_channel_ratio,omitempty"`
	ModelChannelRatio       float64          `json:"model_channel_ratio,omitempty"`
	ChargeRate              float64          `json:"charge_rate,omitempty"`
	InputQuantity           float64          `json:"input_quantity,omitempty"`
	OutputQuantity          float64          `json:"output_quantity,omitempty"`
	CacheReadQuantity       float64          `json:"cache_read_quantity,omitempty"`
	CacheWriteQuantity      float64          `json:"cache_write_quantity,omitempty"`
	InputAmount             float64          `json:"input_amount,omitempty"`
	OutputAmount            float64          `json:"output_amount,omitempty"`
	CacheReadAmount         float64          `json:"cache_read_amount,omitempty"`
	CacheWriteAmount        float64          `json:"cache_write_amount,omitempty"`
	Amount                  float64          `json:"amount,omitempty"`
	ChargeAmount            int64            `json:"charge_amount,omitempty"`
	PricingDecision         *PricingDecision `json:"pricing_decision,omitempty"`
	ImageToolCalls          int              `json:"image_tool_calls,omitempty"`
	ImageToolOutputTokens   int              `json:"image_tool_output_tokens,omitempty"`
	ImageToolAmount         float64          `json:"image_tool_amount,omitempty"`
	ImageToolChargeAmount   int64            `json:"image_tool_charge_amount,omitempty"`
}

// BillingDecision is the stable, request-level explanation of billing inputs
// and the selected charge. Detailed token quantities remain in the log fields.
type BillingDecision struct {
	Version                 string           `json:"version"`
	Stage                   string           `json:"stage"`
	PriceUnit               string           `json:"price_unit,omitempty"`
	Currency                string           `json:"currency,omitempty"`
	PricingSource           string           `json:"pricing_source,omitempty"`
	UsageSource             string           `json:"usage_source,omitempty"`
	SettlementMode          string           `json:"settlement_mode,omitempty"`
	EffectiveRatio          float64          `json:"effective_ratio,omitempty"`
	ChargeRate              float64          `json:"charge_rate,omitempty"`
	Amount                  float64          `json:"amount,omitempty"`
	ChargeAmount            int64            `json:"charge_amount,omitempty"`
	PrechargePolicy         string           `json:"precharge_policy,omitempty"`
	PrechargePolicySource   string           `json:"precharge_policy_source,omitempty"`
	PrechargePolicyVersion  string           `json:"precharge_policy_version,omitempty"`
	PrechargeReservedTokens int64            `json:"precharge_reserved_tokens,omitempty"`
	PricingDecision         *PricingDecision `json:"pricing_decision,omitempty"`
}

type ImageBillingMode string

const (
	ImageBillingModeUnsupported ImageBillingMode = "unsupported"
	ImageBillingModePerImage    ImageBillingMode = "per_image"
	ImageBillingModePerCall     ImageBillingMode = "per_call"
	ImageBillingModeTokenBased  ImageBillingMode = "token_based"
)

func (snapshot BillingSnapshot) ApplyToLog(log *model.Log) {
	if log == nil {
		return
	}
	log.BillingPriceUnit = snapshot.PriceUnit
	log.BillingCurrency = snapshot.Currency
	log.BillingPricingSource = snapshot.PricingSource
	log.BillingUsageSource = snapshot.UsageSource
	log.BillingEstimateSource = snapshot.EstimateSource
	log.BillingSettlementMode = snapshot.SettlementMode
	log.BillingEffectiveRatio = snapshot.EffectiveRatio
	log.BillingGroupChannelRatio = snapshot.GroupChannelRatio
	log.BillingModelChannelRatio = snapshot.ModelChannelRatio
	log.BillingChargeRate = snapshot.ChargeRate
	log.BillingInputQuantity = snapshot.InputQuantity
	log.BillingOutputQuantity = snapshot.OutputQuantity
	log.BillingCacheReadQuantity = snapshot.CacheReadQuantity
	log.BillingCacheWriteQuantity = snapshot.CacheWriteQuantity
	log.BillingInputAmount = snapshot.InputAmount
	log.BillingOutputAmount = snapshot.OutputAmount
	log.BillingCacheReadAmount = snapshot.CacheReadAmount
	log.BillingCacheWriteAmount = snapshot.CacheWriteAmount
	log.BillingAmount = snapshot.Amount
	log.BillingChargeAmount = snapshot.ChargeAmount
	if snapshot.PricingDecision != nil {
		log.BillingOfficialAnchorAmount = snapshot.Amount
		log.BillingOfficialAnchorCurrency = snapshot.Currency
		log.BillingOfficialAnchorBaseAmount = snapshot.PricingDecision.OfficialAnchor.Amount
		log.BillingSellBaseAmount = snapshot.PricingDecision.SelectedSell.Amount
		log.BillingCostFloorBaseAmount = snapshot.PricingDecision.CostFloor.Amount
		log.BillingSelectedSellBaseAmount = snapshot.PricingDecision.SelectedSell.Amount
		log.BillingPricingDecisionReason = snapshot.PricingDecision.Reason
		log.BillingCostFloorTriggered = snapshot.PricingDecision.Reason == PricingDecisionReasonCostFloor
	}
	log.BillingImageToolCalls = snapshot.ImageToolCalls
	log.BillingImageToolOutputTokens = snapshot.ImageToolOutputTokens
	log.BillingImageToolAmount = snapshot.ImageToolAmount
	log.BillingImageToolChargeAmount = snapshot.ImageToolChargeAmount
	decision := BillingDecision{
		Version:                 "v1",
		Stage:                   "settlement_pending",
		PriceUnit:               snapshot.PriceUnit,
		Currency:                snapshot.Currency,
		PricingSource:           snapshot.PricingSource,
		UsageSource:             snapshot.UsageSource,
		SettlementMode:          snapshot.SettlementMode,
		EffectiveRatio:          snapshot.EffectiveRatio,
		ChargeRate:              snapshot.ChargeRate,
		Amount:                  snapshot.Amount,
		ChargeAmount:            snapshot.ChargeAmount,
		PrechargePolicy:         snapshot.PrechargePolicy,
		PrechargePolicySource:   snapshot.PrechargePolicySource,
		PrechargePolicyVersion:  snapshot.PrechargePolicyVersion,
		PrechargeReservedTokens: snapshot.PrechargeReservedTokens,
		PricingDecision:         snapshot.PricingDecision,
	}
	if payload, err := json.Marshal(decision); err == nil {
		log.BillingDecision = string(payload)
	}
	if snapshot.PricingDecision != nil {
		switch snapshot.PricingDecision.Reason {
		case PricingDecisionReasonCostFloor:
			log.BillingPricingRuleVersion = PricingRuleVersionCostFloorV1
		default:
			log.BillingPricingRuleVersion = PricingRuleVersionOfficialAnchorV1
		}
	}
}

func (snapshot *BillingSnapshot) SetBillingRatioBreakdown(ratio model.BillingRatioBreakdown) {
	if snapshot == nil {
		return
	}
	snapshot.EffectiveRatio = ratio.EffectiveRatio
	snapshot.GroupChannelRatio = ratio.GroupChannelRatio
	snapshot.ModelChannelRatio = ratio.ModelChannelRatio
}

func ComputeTextPreConsumedQuota(promptTokens int, maxCompletionTokens int, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeTextPreConsumedBillingSnapshot(promptTokens, maxCompletionTokens, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeTextPreConsumedBillingSnapshot(promptTokens int, maxCompletionTokens int, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	return ComputeTextPreConsumedBillingSnapshotWithReservedTokens(promptTokens, maxCompletionTokens, config.PreConsumedQuota, pricing, groupRatio)
}

// ComputeTextPreConsumedBillingSnapshotWithReservedTokens uses an explicit
// request-time reserve instead of the global default reserve.
func ComputeTextPreConsumedBillingSnapshotWithReservedTokens(promptTokens int, maxCompletionTokens int, reservedTokens int64, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if reservedTokens < 0 {
		reservedTokens = 0
	}
	completionBudget := float64(reservedTokens)
	if maxCompletionTokens > 0 {
		completionBudget += float64(maxCompletionTokens)
	}
	return buildBillingSnapshot(
		float64(promptTokens),
		completionBudget,
		pricing.InputPrice,
		pricing.OutputPrice,
		pricing,
		groupRatio,
		promptTokens > 0 || maxCompletionTokens > 0,
	)
}

func ComputeTextQuota(promptTokens int, completionTokens int, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeTextBillingSnapshot(promptTokens, completionTokens, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeTextBillingSnapshot(promptTokens int, completionTokens int, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	return buildBillingSnapshot(
		float64(promptTokens),
		float64(completionTokens),
		pricing.InputPrice,
		pricing.OutputPrice,
		pricing,
		groupRatio,
		promptTokens > 0 || completionTokens > 0,
	)
}

func ComputeTextBillingSnapshotWithUsage(usage relaymodel.Usage, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	promptTokens := usage.PromptTokens
	completionTokens := usage.CompletionTokens
	cacheReadTokens := 0
	cacheWriteTokens := 0
	if usage.PromptTokensDetails != nil {
		cacheReadTokens = usage.PromptTokensDetails.CacheReadTokens
		if cacheReadTokens <= 0 {
			cacheReadTokens = usage.PromptTokensDetails.CachedTokens
		}
		cacheWriteTokens = usage.PromptTokensDetails.CacheCreationTokens
	}
	if cacheReadTokens < 0 {
		cacheReadTokens = 0
	}
	if cacheWriteTokens < 0 {
		cacheWriteTokens = 0
	}
	if cacheReadTokens > promptTokens {
		cacheReadTokens = promptTokens
	}
	if cacheWriteTokens > promptTokens-cacheReadTokens {
		cacheWriteTokens = promptTokens - cacheReadTokens
	}
	regularInputTokens := promptTokens - cacheReadTokens - cacheWriteTokens
	if regularInputTokens < 0 {
		regularInputTokens = 0
	}
	inputAmount, err := AmountFromPrice(pricing.InputPrice, pricing.PriceUnit, float64(regularInputTokens))
	if err != nil {
		return BillingSnapshot{}, err
	}
	cacheReadAmount, err := textCacheBillingAmount(pricing, model.ProviderModelPriceComponentTextCacheRead, promptTokens, cacheReadTokens)
	if err != nil {
		return BillingSnapshot{}, err
	}
	cacheWriteAmount, err := textCacheBillingAmount(pricing, model.ProviderModelPriceComponentTextCacheWrite, promptTokens, cacheWriteTokens)
	if err != nil {
		return BillingSnapshot{}, err
	}
	outputAmount, err := AmountFromPrice(pricing.OutputPrice, pricing.PriceUnit, float64(completionTokens))
	if err != nil {
		return BillingSnapshot{}, err
	}
	snapshot, err := ComputeExplicitAmountBillingSnapshot(
		float64(promptTokens),
		float64(completionTokens),
		inputAmount+cacheReadAmount+cacheWriteAmount,
		outputAmount,
		pricing,
		groupRatio,
		promptTokens > 0 || completionTokens > 0,
	)
	if err != nil {
		return BillingSnapshot{}, err
	}
	snapshot.CacheReadQuantity = float64(cacheReadTokens)
	snapshot.CacheWriteQuantity = float64(cacheWriteTokens)
	snapshot.CacheReadAmount = cacheReadAmount
	snapshot.CacheWriteAmount = cacheWriteAmount
	return snapshot, nil
}

func textCacheBillingAmount(pricing model.ResolvedModelPricing, componentType string, promptTokens, quantity int) (float64, error) {
	component, ok := model.SelectProviderPriceComponent(pricing.PriceComponents, componentType, map[string]string{
		"mode": "standard", "input_type": "text_image_video", "prompt_tokens": fmt.Sprintf("%d", promptTokens),
	})
	price, unit := pricing.InputPrice, pricing.PriceUnit
	if quantity <= 0 {
		return 0, nil
	}
	if ok {
		if component.InputPrice > 0 {
			price = component.InputPrice
		} else if component.OutputPrice > 0 {
			price = component.OutputPrice
		} else {
			return AmountFromPrice(price, unit, float64(quantity))
		}
		unit = component.PriceUnit
		if component.Currency != "" && normalizeCurrency(component.Currency) != normalizeCurrency(pricing.Currency) {
			return 0, fmt.Errorf("cache pricing currency %s differs from model currency %s", component.Currency, pricing.Currency)
		}
	}
	return AmountFromPrice(price, unit, float64(quantity))
}

func ComputeImageQuota(imageCount int, multiplier float64, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeImageBillingSnapshot(imageCount, multiplier, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeImageBillingSnapshot(imageCount int, multiplier float64, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	switch ResolveImageBillingMode(pricing) {
	case ImageBillingModePerImage:
		return ComputeImagePerImageBillingSnapshot(imageCount, multiplier, pricing, groupRatio)
	case ImageBillingModePerCall:
		return ComputeImagePerCallBillingSnapshot(imageCount, pricing, groupRatio)
	case ImageBillingModeTokenBased:
		return BillingSnapshot{}, fmt.Errorf("image token-based billing requires explicit usage for model %s", strings.TrimSpace(pricing.Model))
	default:
		return BillingSnapshot{}, fmt.Errorf("unsupported image billing mode for model %s with price_unit %s", strings.TrimSpace(pricing.Model), strings.TrimSpace(pricing.PriceUnit))
	}
}

func ComputeTraditionalImageTokenBasedBillingSnapshot(promptTokens int, imageOutputTokens int, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	return ComputeTokenBasedBillingSnapshot(float64(promptTokens), float64(imageOutputTokens), pricing, groupRatio)
}

func ComputeTokenBasedBillingSnapshot(inputQuantity float64, outputQuantity float64, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if ResolveImageBillingMode(pricing) != ImageBillingModeTokenBased {
		return BillingSnapshot{}, fmt.Errorf("traditional image token-based billing requires token-based pricing for model %s", strings.TrimSpace(pricing.Model))
	}
	return buildBillingSnapshot(
		inputQuantity,
		outputQuantity,
		pricing.InputPrice,
		pricing.OutputPrice,
		pricing,
		groupRatio,
		inputQuantity > 0 || outputQuantity > 0,
	)
}

func ComputeResponseImageToolTokenBasedBillingSnapshot(outputQuantity float64, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if ResolveImageBillingMode(pricing) != ImageBillingModeTokenBased {
		return BillingSnapshot{}, fmt.Errorf("responses image tool token-based billing requires token-based pricing for model %s", strings.TrimSpace(pricing.Model))
	}
	return buildBillingSnapshot(
		0,
		outputQuantity,
		0,
		pricing.OutputPrice,
		pricing,
		groupRatio,
		outputQuantity > 0,
	)
}

func ComputeExplicitAmountBillingSnapshot(inputQuantity float64, outputQuantity float64, inputAmount float64, outputAmount float64, pricing model.ResolvedModelPricing, groupRatio float64, hasUsage bool) (BillingSnapshot, error) {
	if _, err := model.PriceUnitBaseQuantity(pricing.PriceUnit); err != nil {
		return BillingSnapshot{}, err
	}
	snapshot := BillingSnapshot{
		PriceUnit:      normalizePriceUnit(pricing.PriceUnit),
		Currency:       normalizeCurrency(pricing.Currency),
		EffectiveRatio: groupRatio,
		InputQuantity:  inputQuantity,
		OutputQuantity: outputQuantity,
		InputAmount:    inputAmount,
		OutputAmount:   outputAmount,
	}
	snapshot.Amount = snapshot.InputAmount + snapshot.OutputAmount
	if snapshot.Amount > 0 {
		chargeRate, err := model.GetBillingCurrencyChargeRate(snapshot.Currency)
		if err != nil {
			if groupRatio != 0 {
				return BillingSnapshot{}, err
			}
		} else {
			snapshot.ChargeRate = chargeRate
		}
	}
	rawChargeAmount := snapshot.Amount * snapshot.ChargeRate * groupRatio
	snapshot.ChargeAmount = normalizeQuota(rawChargeAmount, hasUsage, pricing, groupRatio)
	applyPricingDecision(&snapshot)
	return snapshot, nil
}

func ResolveImageBillingMode(pricing model.ResolvedModelPricing) ImageBillingMode {
	switch normalizePriceUnit(pricing.PriceUnit) {
	case model.ProviderPriceUnitPerImage:
		return ImageBillingModePerImage
	case model.ProviderPriceUnitPerRequest, model.ProviderPriceUnitPerTask:
		return ImageBillingModePerCall
	case "", model.ProviderPriceUnitPer1MTokens, model.ProviderPriceUnitPer1KTokens, model.ProviderPriceUnitPer1KChars:
		return ImageBillingModeTokenBased
	default:
		return ImageBillingModeUnsupported
	}
}

func ComputeImagePerImageQuota(imageCount int, multiplier float64, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeImagePerImageBillingSnapshot(imageCount, multiplier, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeImagePerImageBillingSnapshot(imageCount int, multiplier float64, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if imageCount <= 0 {
		return BillingSnapshot{
			PriceUnit:      normalizePriceUnit(pricing.PriceUnit),
			Currency:       normalizeCurrency(pricing.Currency),
			EffectiveRatio: groupRatio,
		}, nil
	}
	quantity := float64(imageCount) * multiplier
	return buildSingleSidedBillingSnapshot(quantity, primaryUnitPrice(pricing), pricing, groupRatio)
}

func ComputeImagePerCallQuota(imageCount int, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeImagePerCallBillingSnapshot(imageCount, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeImagePerCallBillingSnapshot(imageCount int, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if imageCount <= 0 {
		return BillingSnapshot{
			PriceUnit:      normalizePriceUnit(pricing.PriceUnit),
			Currency:       normalizeCurrency(pricing.Currency),
			EffectiveRatio: groupRatio,
		}, nil
	}
	return buildSingleSidedBillingSnapshot(1, primaryUnitPrice(pricing), pricing, groupRatio)
}

func ComputeAudioSpeechQuota(charCount int, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeAudioSpeechBillingSnapshot(charCount, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeAudioSpeechBillingSnapshot(charCount int, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if charCount <= 0 {
		return BillingSnapshot{
			PriceUnit:      normalizePriceUnit(pricing.PriceUnit),
			Currency:       normalizeCurrency(pricing.Currency),
			EffectiveRatio: groupRatio,
		}, nil
	}
	return buildSingleSidedBillingSnapshot(float64(charCount), primaryUnitPrice(pricing), pricing, groupRatio)
}

func ComputeAudioTextQuota(tokenCount int, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeAudioTextBillingSnapshot(tokenCount, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeAudioTextBillingSnapshot(tokenCount int, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if tokenCount <= 0 {
		return BillingSnapshot{
			PriceUnit:      normalizePriceUnit(pricing.PriceUnit),
			Currency:       normalizeCurrency(pricing.Currency),
			EffectiveRatio: groupRatio,
		}, nil
	}
	return buildSingleSidedBillingSnapshot(float64(tokenCount), primaryUnitPrice(pricing), pricing, groupRatio)
}

func ComputeVideoQuota(quantity float64, pricing model.ResolvedModelPricing, groupRatio float64) (int64, error) {
	snapshot, err := ComputeVideoBillingSnapshot(quantity, pricing, groupRatio)
	if err != nil {
		return 0, err
	}
	return snapshot.ChargeAmount, nil
}

func ComputeVideoBillingSnapshot(quantity float64, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	if quantity <= 0 {
		return BillingSnapshot{
			PriceUnit:      normalizePriceUnit(pricing.PriceUnit),
			Currency:       normalizeCurrency(pricing.Currency),
			EffectiveRatio: groupRatio,
		}, nil
	}
	return buildSingleSidedBillingSnapshot(quantity, primaryUnitPrice(pricing), pricing, groupRatio)
}

func FormatPricingLog(pricing model.ResolvedModelPricing, groupRatio float64) string {
	source := strings.TrimSpace(pricing.Source)
	if source == "" {
		source = "unknown"
	}
	component := strings.TrimSpace(pricing.MatchedComponent)
	condition := strings.TrimSpace(pricing.MatchedCondition)
	return fmt.Sprintf(
		"计费: source=%s provider=%s type=%s component=%s condition=%s unit=%s currency=%s input=%.6f output=%.6f effective_ratio=%.6f",
		source,
		strings.TrimSpace(pricing.Provider),
		strings.TrimSpace(pricing.Type),
		component,
		condition,
		strings.TrimSpace(pricing.PriceUnit),
		strings.TrimSpace(pricing.Currency),
		pricing.InputPrice,
		pricing.OutputPrice,
		groupRatio,
	)
}

func buildSingleSidedBillingSnapshot(quantity float64, price float64, pricing model.ResolvedModelPricing, groupRatio float64) (BillingSnapshot, error) {
	return buildBillingSnapshot(
		quantity,
		0,
		price,
		0,
		pricing,
		groupRatio,
		quantity > 0,
	)
}

func buildBillingSnapshot(inputQuantity float64, outputQuantity float64, inputPrice float64, outputPrice float64, pricing model.ResolvedModelPricing, groupRatio float64, hasUsage bool) (BillingSnapshot, error) {
	snapshot := BillingSnapshot{
		PriceUnit:      normalizePriceUnit(pricing.PriceUnit),
		Currency:       normalizeCurrency(pricing.Currency),
		EffectiveRatio: groupRatio,
		InputQuantity:  inputQuantity,
		OutputQuantity: outputQuantity,
	}
	var err error
	snapshot.InputAmount, err = AmountFromPrice(inputPrice, snapshot.PriceUnit, inputQuantity)
	if err != nil {
		return BillingSnapshot{}, err
	}
	snapshot.OutputAmount, err = AmountFromPrice(outputPrice, snapshot.PriceUnit, outputQuantity)
	if err != nil {
		return BillingSnapshot{}, err
	}
	snapshot.Amount = snapshot.InputAmount + snapshot.OutputAmount
	if snapshot.Amount > 0 {
		chargeRate, err := model.GetBillingCurrencyChargeRate(snapshot.Currency)
		if err != nil {
			if groupRatio != 0 {
				return BillingSnapshot{}, err
			}
		} else {
			snapshot.ChargeRate = chargeRate
		}
	}
	rawChargeAmount := snapshot.Amount * snapshot.ChargeRate * groupRatio
	snapshot.ChargeAmount = normalizeQuota(rawChargeAmount, hasUsage, pricing, groupRatio)
	applyPricingDecision(&snapshot)
	return snapshot, nil
}

func applyPricingDecision(snapshot *BillingSnapshot) {
	applyPricingDecisionWithProcurementCost(snapshot, MoneyAmount{}, CurrentPricingPolicy())
}

func applyPricingDecisionWithProcurementCost(snapshot *BillingSnapshot, procurementCost MoneyAmount, policy PricingPolicy) {
	if snapshot == nil {
		return
	}
	decision := DecidePricing(PricingDecisionInput{
		OfficialAnchor: MoneyAmount{
			Amount:   snapshot.Amount,
			Currency: snapshot.Currency,
		},
		CurrentCharge: MoneyAmount{
			Amount:   float64(snapshot.ChargeAmount),
			Currency: model.BillingCurrencyCodeYYC,
		},
		ProcurementCost: procurementCost,
		Policy:          policy,
	})
	snapshot.PricingDecision = &decision
	if decision.SelectedCharge.Amount > float64(snapshot.ChargeAmount) {
		snapshot.ChargeAmount = int64(decision.SelectedCharge.Amount)
	}
}

func ApplyEstimatedProcurementCostFloor(snapshot *BillingSnapshot, channelID string, modelName string) error {
	if snapshot == nil {
		return nil
	}
	// P5 §A.4 step 2: optionally drive the cost floor from a cached billing-service
	// quote. Strictly gated — when the flag is off or the cache is empty, the
	// existing local procurement path runs unchanged. Failures (DB miss, fresh
	// check, capacity mismatch) silently fall back to local; no fail-closed.
	if config.BillingServiceCostRateFloorEnabled {
		units := floorCapacityUnitsForCacheLookup(snapshot)
		if rate, ok := model.ResolveChannelModelCostRateWithDB(model.DB, channelID, modelName, units); ok {
			if model.IsChannelModelCostRateFresh(rate, time.Now(), config.BillingServiceCostRateFloorTTLSeconds) {
				policy := CurrentPricingPolicy()
				policy.TargetMargin = model.ResolveChannelModelTargetMarginWithDB(model.DB, channelID, modelName)
				applyPricingDecisionWithProcurementCost(snapshot, MoneyAmount{
					Amount:   rate.UnitCostYyc * procurementConsumptionQuantityFromSnapshot(snapshot),
					Currency: model.BillingCurrencyCodeCNY,
				}, policy)
				return nil
			}
		}
	}
	candidates := procurementConsumptionCandidatesFromSnapshot(snapshot)
	if len(candidates) == 0 {
		return nil
	}
	for _, candidate := range candidates {
		result, err := model.EstimateChannelProcurementCost(model.ProcurementConsumeInput{
			ChannelID:    channelID,
			ScopeType:    procurementScopeTypeFromModelName(modelName),
			ScopeValue:   strings.TrimSpace(modelName),
			CapacityUnit: candidate.CapacityUnit,
			Quantity:     candidate.Quantity,
		})
		if err != nil {
			return err
		}
		// A cost floor may affect a user's charge only when the full usage is
		// covered by authoritative procurement data. Estimated or partial cost
		// coverage belongs in reconciliation, not in the online charge path.
		if result.CoveredQuantity <= 0 || result.MissingQuantity > 0 || result.TotalCostAmount <= 0 {
			continue
		}
		if result.CostSource != model.ProcurementCostSourceActual && result.CostSource != model.ProcurementCostSourceZeroCost {
			continue
		}
		// Per-model target margin (falls back to the global policy) drives the floor.
		policy := CurrentPricingPolicy()
		policy.TargetMargin = model.ResolveChannelModelTargetMarginWithDB(model.DB, channelID, modelName)
		applyPricingDecisionWithProcurementCost(snapshot, MoneyAmount{
			Amount:   result.TotalCostAmount,
			Currency: model.BillingCurrencyCodeCNY,
		}, policy)
		return nil
	}
	return nil
}

func procurementConsumptionCandidatesFromSnapshot(snapshot *BillingSnapshot) []procurementConsumptionCandidate {
	if snapshot == nil {
		return nil
	}
	candidates := make([]procurementConsumptionCandidate, 0, 2)
	seen := map[string]struct{}{}
	appendCandidate := func(capacityUnit string, quantity float64) {
		normalizedUnit := strings.TrimSpace(strings.ToLower(capacityUnit))
		if normalizedUnit == "" || quantity <= 0 {
			return
		}
		if _, ok := seen[normalizedUnit]; ok {
			return
		}
		seen[normalizedUnit] = struct{}{}
		candidates = append(candidates, procurementConsumptionCandidate{
			CapacityUnit: normalizedUnit,
			Quantity:     quantity,
		})
	}
	appendCandidate(procurementCurrencyEquivalentCapacityUnitFromSnapshot(snapshot), snapshot.Amount)
	appendCandidate(procurementCapacityUnitFromSnapshot(snapshot), procurementConsumptionQuantityFromSnapshot(snapshot))
	return candidates
}

func procurementCurrencyEquivalentCapacityUnitFromSnapshot(snapshot *BillingSnapshot) string {
	if snapshot == nil {
		return ""
	}
	currency := strings.TrimSpace(strings.ToLower(snapshot.Currency))
	if currency == "" {
		return ""
	}
	return currency + "_equivalent"
}

func procurementCapacityUnitFromSnapshot(snapshot *BillingSnapshot) string {
	if snapshot == nil {
		return ""
	}
	switch strings.TrimSpace(strings.ToLower(snapshot.PriceUnit)) {
	case model.ProviderPriceUnitPerImage:
		return "image"
	case model.ProviderPriceUnitPerRequest, model.ProviderPriceUnitPerTask:
		return "request"
	case model.ProviderPriceUnitPer1KChars:
		return "char"
	case model.ProviderPriceUnitPerSecond:
		return "second"
	case model.ProviderPriceUnitPerMinute:
		return "minute"
	case model.ProviderPriceUnitPerVideo:
		return "video"
	case "", model.ProviderPriceUnitPer1MTokens, model.ProviderPriceUnitPer1KTokens:
		return "token"
	default:
		return "token"
	}
}

func procurementConsumptionQuantityFromSnapshot(snapshot *BillingSnapshot) float64 {
	if snapshot == nil {
		return 0
	}
	switch procurementCapacityUnitFromSnapshot(snapshot) {
	case "token":
		return snapshot.InputQuantity + snapshot.OutputQuantity + snapshot.CacheReadQuantity + snapshot.CacheWriteQuantity
	default:
		return snapshot.InputQuantity + snapshot.OutputQuantity
	}
}

func procurementScopeTypeFromModelName(modelName string) string {
	if strings.TrimSpace(modelName) == "" {
		return "global"
	}
	return "model"
}

// floorCapacityUnitsForCacheLookup returns the capacity units the cached service
// quote can be matched against, derived from the snapshot's pricing. Mirrors the
// procurement units logic so a cache hit only fires when the units align.
func floorCapacityUnitsForCacheLookup(snapshot *BillingSnapshot) []string {
	if snapshot == nil {
		return nil
	}
	units := make([]string, 0, 2)
	if unit := procurementCapacityUnitFromSnapshot(snapshot); unit != "" {
		units = append(units, unit)
	}
	if unit := procurementCurrencyEquivalentCapacityUnitFromSnapshot(snapshot); unit != "" && unit != units[0] {
		units = append(units, unit)
	}
	return units
}

func primaryUnitPrice(pricing model.ResolvedModelPricing) float64 {
	if pricing.InputPrice > 0 {
		return pricing.InputPrice
	}
	if pricing.OutputPrice > 0 {
		return pricing.OutputPrice
	}
	return 0
}

// AmountFromPrice applies the quoted unit to a raw usage quantity.
func AmountFromPrice(price float64, priceUnit string, quantity float64) (float64, error) {
	base, err := model.PriceUnitBaseQuantity(priceUnit)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(price) || math.IsInf(price, 0) || math.IsNaN(quantity) || math.IsInf(quantity, 0) {
		return 0, fmt.Errorf("non-finite billing price or quantity for unit %s", priceUnit)
	}
	if price <= 0 || quantity <= 0 {
		return 0, nil
	}
	// All supported bases are powers of ten. An exact shift preserves very
	// small prices that decimal.Div would round to its default precision.
	amount, _ := decimal.NewFromFloat(price).Mul(decimal.NewFromFloat(quantity)).Shift(-int32(math.Log10(base))).Float64()
	return amount, nil
}

func normalizePriceUnit(priceUnit string) string {
	return strings.TrimSpace(strings.ToLower(priceUnit))
}

func normalizeCurrency(currency string) string {
	normalized := strings.TrimSpace(strings.ToUpper(currency))
	if normalized == "" {
		return model.ProviderPriceCurrencyUSD
	}
	return normalized
}

func normalizeQuota(raw float64, hasUsage bool, pricing model.ResolvedModelPricing, groupRatio float64) int64 {
	if raw <= 0 {
		if hasUsage && groupRatio != 0 && pricing.IsConfigured() {
			return 1
		}
		return 0
	}
	return int64(math.Ceil(raw))
}
