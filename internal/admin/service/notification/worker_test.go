package notification

import (
	"strings"
	"testing"

	"github.com/yeying-community/router/internal/admin/model"
)

func TestRenderUserNotificationNormalizesLegacyYYCAmounts(t *testing.T) {
	for _, testCase := range []struct {
		name string
		row  model.UserNotificationEvent
		want []string
	}{
		{
			name: "top-up fulfilled",
			row: model.UserNotificationEvent{
				YYCVersion: model.YYCLedgerVersionLegacy,
				EventType:  model.UserNotificationEventTypeTopupFulfilled,
				Payload:    `{"order_id":"order-1","amount":1,"currency":"CNY","quota":100}`,
			},
			want: []string{"200"},
		},
		{
			name: "low balance",
			row: model.UserNotificationEvent{
				YYCVersion: model.YYCLedgerVersionLegacy,
				EventType:  model.UserNotificationEventTypeBalanceLow,
				Payload:    `{"balance":50,"threshold":100}`,
			},
			want: []string{"100 YYC", "200 YYC"},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, body, err := renderUserNotification(testCase.row)
			if err != nil {
				t.Fatal(err)
			}
			for _, expected := range testCase.want {
				if !strings.Contains(body, expected) {
					t.Fatalf("notification body %q does not contain normalized amount %q", body, expected)
				}
			}
		})
	}
}
