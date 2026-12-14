package billing

import (
	"math"
	"testing"

	adminmodel "github.com/yeying-community/router/internal/admin/model"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
)

func TestMillionTokenBillingMatchesLegacyAmountsAndSettlement(t *testing.T) {
	for _, price := range []float64{0, 0.000000001, 0.0003, 0.001, 0.01, 1} {
		for _, currency := range []string{"USD", "CNY"} {
			for _, ratio := range []float64{0, 0.1, 1, 1.5} {
				for _, quantity := range []int{0, 1, 999, 1000, 1001, 1_000_000} {
					old := adminmodel.ResolvedModelPricing{Model: "model", InputPrice: price, OutputPrice: price * 3, PriceUnit: adminmodel.ProviderPriceUnitPer1KTokens, Currency: currency}
					current := old
					current.InputPrice, current.OutputPrice, current.PriceUnit = adminmodel.NormalizeTokenPrices(old.InputPrice, old.OutputPrice, old.PriceUnit)
					a, err := ComputeTextBillingSnapshot(quantity, quantity/3, old, ratio)
					if err != nil {
						t.Fatal(err)
					}
					b, err := ComputeTextBillingSnapshot(quantity, quantity/3, current, ratio)
					if err != nil {
						t.Fatal(err)
					}
					if a.InputAmount != b.InputAmount || a.OutputAmount != b.OutputAmount || a.Amount != b.Amount || a.ChargeAmount != b.ChargeAmount {
						t.Fatalf("price=%g currency=%s ratio=%g tokens=%d old=%+v current=%+v", price, currency, ratio, quantity, a, b)
					}
					preOld, err := ComputeTextPreConsumedBillingSnapshotWithReservedTokens(quantity, 128, 64, old, ratio)
					if err != nil {
						t.Fatal(err)
					}
					preNew, err := ComputeTextPreConsumedBillingSnapshotWithReservedTokens(quantity, 128, 64, current, ratio)
					if err != nil {
						t.Fatal(err)
					}
					if preOld.ChargeAmount != preNew.ChargeAmount || preOld.ChargeAmount-a.ChargeAmount != preNew.ChargeAmount-b.ChargeAmount {
						t.Fatal("precharge/refund mismatch")
					}
					if quantity > 0 && price > 0 && ratio > 0 && a.ChargeAmount < 1 {
						t.Fatal("positive usage must preserve minimum charge")
					}
				}
			}
		}
	}
}

func TestMillionTokenCacheUsesComponentUnitAndTier(t *testing.T) {
	pricing := adminmodel.ResolvedModelPricing{Model: "model", InputPrice: 10, OutputPrice: 30, PriceUnit: adminmodel.ProviderPriceUnitPer1MTokens, Currency: "USD", PriceComponents: []adminmodel.ProviderModelPriceComponentDetail{
		{Component: adminmodel.ProviderModelPriceComponentTextCacheRead, InputPrice: 0.002, PriceUnit: adminmodel.ProviderPriceUnitPer1KTokens, Currency: "USD"},
		{Component: adminmodel.ProviderModelPriceComponentTextCacheRead, Condition: "prompt_tokens_gt=2000", InputPrice: 3, PriceUnit: adminmodel.ProviderPriceUnitPer1MTokens, Currency: "USD"},
		{Component: adminmodel.ProviderModelPriceComponentTextCacheWrite, InputPrice: 12, PriceUnit: adminmodel.ProviderPriceUnitPer1MTokens, Currency: "USD"},
	}}
	for _, tokens := range []int{1000, 3000} {
		usage := relaymodel.Usage{PromptTokens: tokens, CompletionTokens: 100, PromptTokensDetails: &relaymodel.PromptTokensDetails{CacheReadTokens: 300, CacheCreationTokens: 100}}
		snapshot, err := ComputeTextBillingSnapshotWithUsage(usage, pricing, 1)
		if err != nil {
			t.Fatal(err)
		}
		readPrice := 2.0
		if tokens > 2000 {
			readPrice = 3
		}
		want := (float64(tokens-400)*10 + 300*readPrice + 100*12 + 100*30) / 1_000_000
		if math.Abs(snapshot.Amount-want) > 1e-12 {
			t.Fatalf("tokens=%d amount=%g want=%g", tokens, snapshot.Amount, want)
		}
	}
}

func TestMillionTokenImageBillingAndInvalidUnit(t *testing.T) {
	pricing := adminmodel.ResolvedModelPricing{Model: "image", InputPrice: 8, OutputPrice: 30, PriceUnit: adminmodel.ProviderPriceUnitPer1MTokens, Currency: "USD"}
	if ResolveImageBillingMode(pricing) != ImageBillingModeTokenBased {
		t.Fatal("million-token image billing not recognized")
	}
	snapshot, err := ComputeTraditionalImageTokenBasedBillingSnapshot(100, 1000, pricing, 1)
	if err != nil || math.Abs(snapshot.Amount-0.0308) > 1e-12 {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	for _, unit := range []string{"per_unknown", "per_1m_characters"} {
		if _, err := AmountFromPrice(1, unit, 1); err == nil {
			t.Fatalf("accepted unknown unit %q", unit)
		}
	}
	if _, err := AmountFromPrice(math.NaN(), pricing.PriceUnit, 1); err == nil {
		t.Fatal("accepted NaN price")
	}
}

func TestMillionTokenAmountPreservesTinyPrices(t *testing.T) {
	got, err := AmountFromPrice(1e-15, adminmodel.ProviderPriceUnitPer1MTokens, 1)
	if err != nil || got != 1e-21 {
		t.Fatalf("single token amount = %g, err = %v", got, err)
	}
}
