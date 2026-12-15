package log

import (
	"testing"

	"github.com/yeying-community/router/internal/admin/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestLogAmountOrderNormalizesBeforePaging(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Log{}, &model.BillingSettlement{}, &model.ProcurementAttribution{}); err != nil {
		t.Fatal(err)
	}
	old := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = old })
	for _, row := range []*model.Log{
		{Id: "old", UserId: "user", Type: model.LogTypeConsume, CreatedAt: 100, Quota: 100, BillingChargeAmount: 100, YYCVersion: 1},
		{Id: "current", UserId: "user", Type: model.LogTypeConsume, CreatedAt: 101, Quota: 150, BillingChargeAmount: 150, YYCVersion: 2},
	} {
		if err := model.CreateLogWithFinanceRecords(db, row); err != nil {
			t.Fatal(err)
		}
	}
	for page, amount := range []int64{200, 150} {
		rows, err := GetAll(model.LogTypeConsume, 90, 110, "", "", "", "", page, 1, "", "quota", "desc")
		if err != nil || len(rows) != 1 || rows[0].Quota != amount {
			t.Fatalf("admin page %d: want %d, got %+v, err %v", page, amount, rows, err)
		}
		rows, err = GetUser("user", model.LogTypeConsume, 90, 110, "", "", page, 1, "quota", "asc")
		if err != nil || len(rows) != 1 || rows[0].Quota != 350-amount {
			t.Fatalf("user page %d: want %d, got %+v, err %v", page, 350-amount, rows, err)
		}
	}
}
