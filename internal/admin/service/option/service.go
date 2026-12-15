package option

import (
	"fmt"
	"strings"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/helper"
	"github.com/yeying-community/router/internal/admin/model"
	_ "github.com/yeying-community/router/internal/admin/repository/option"
)

func isFileManagedOptionKey(key string) bool {
	switch strings.TrimSpace(key) {
	case "ServerAddress", "TopUpLink", "TopUpSignSecret", "TopUpCallbackToken":
		return true
	default:
		return false
	}
}

func GetOptions() []*model.Option {
	options := make([]*model.Option, 0)
	config.OptionMapRWMutex.Lock()
	for k, v := range config.OptionMap {
		if isFileManagedOptionKey(k) {
			continue
		}
		if strings.HasSuffix(k, "Token") || strings.HasSuffix(k, "Secret") {
			continue
		}
		options = append(options, &model.Option{
			Key:   k,
			Value: helper.Interface2String(v),
		})
	}
	config.OptionMapRWMutex.Unlock()
	return options
}

func UpdateOption(key string, value string) error {
	if isFileManagedOptionKey(key) {
		return fmt.Errorf("配置项 %s 仅支持通过配置文件设置", strings.TrimSpace(key))
	}
	if strings.TrimSpace(key) == "DefaultUserGroup" {
		return fmt.Errorf("DefaultUserGroup 已废弃，请通过套餐、充值或兑换码配置用户权益")
	}
	return model.UpdateOption(strings.TrimSpace(key), value)
}
