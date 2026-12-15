package topup

import (
	"encoding/json"
	"testing"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
)

func TestPublicTopupPlanCreditPreview(t *testing.T) {
	previous := config.QuotaPerUnit
	config.QuotaPerUnit = 500000
	t.Cleanup(func() { config.QuotaPerUnit = previous })
	plans := publicTopupPlans([]model.TopupPlan{
		{Id: "sale", Amount: 10, AmountCurrency: "CNY", QuotaAmount: 2.000001, QuotaCurrency: "USD"},
		{Id: "missing", QuotaAmount: 300, QuotaCurrency: "MISSING"},
		{Id: "direct", Amount: 2, QuotaAmount: 12345, QuotaCurrency: "YYC"},
	})
	if len(plans) != 3 || plans[0].CreditAmount != 1000001 || plans[2].CreditAmount != 12345 {
		t.Fatalf("unexpected plan estimates: %+v", plans)
	}
	data, err := json.Marshal(plans)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0]["credit_amount"] != float64(1000001) || rows[0]["amount"] != float64(10) || rows[0]["quota_currency"] != "USD" {
		t.Fatalf("unexpected preview: %s", data)
	}
	if _, exists := rows[1]["credit_amount"]; exists {
		t.Fatalf("unavailable plan must omit credit_amount: %s", data)
	}
}
