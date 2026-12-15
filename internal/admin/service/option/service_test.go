package option

import (
	"testing"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestYYCOptionsValidateBeforePersistence(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.AutoMigrate(&model.Option{}); err != nil {
		t.Fatal(err)
	}
	oldDB, oldMap, oldTokens := model.DB, config.OptionMap, config.PrechargeReserveTokens
	defer func() { model.DB, config.OptionMap, config.PrechargeReserveTokens = oldDB, oldMap, oldTokens }()
	model.DB, config.OptionMap = db, map[string]string{}
	if err := model.UpdateOptionMap("QuotaPerUnit", "500000"); err != nil || config.OptionMap["QuotaPerUnit"] != "1000000" {
		t.Fatalf("old override applied: %v %v", config.OptionMap, err)
	}
	if err := UpdateOption(" QuotaPerUnit ", "500000"); err == nil {
		t.Fatal("wrote fixed rate")
	}
	for _, value := range []string{"", " ", "-1", "1.5", "1e3", "9007199254740992"} {
		if err := UpdateOption("PreConsumedQuota", value); err == nil {
			t.Fatalf("accepted invalid value %q", value)
		}
	}
	var count int64
	if err := db.Model(&model.Option{}).Count(&count).Error; err != nil || count != 0 || config.PrechargeReserveTokens != oldTokens {
		t.Fatalf("invalid update persisted: %d %v", count, err)
	}
	for _, tc := range []struct {
		input, stored string
		tokens        int64
	}{{"0", "0", 0}, {" 0500 ", "500", 500}, {"9007199254740991", "9007199254740991", 9007199254740991}} {
		if err := UpdateOption("PreConsumedQuota", tc.input); err != nil {
			t.Fatal(err)
		}
		var row model.Option
		if err := db.First(&row, "key = ?", "PreConsumedQuota").Error; err != nil || row.Value != tc.stored || config.OptionMap[row.Key] != tc.stored || config.ReadPrechargeReserveTokens() != tc.tokens {
			t.Fatalf("unexpected option %v, err %v", row, err)
		}
	}
}
