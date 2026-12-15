package model

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/logger"
)

const SystemSettingsTableName = "system_settings"

var deprecatedRewardOptionKeys = map[string]struct{}{
	"QuotaForNewUser": {},
	"QuotaForInviter": {},
	"QuotaForInvitee": {},
}

var deprecatedOptionKeys = map[string]struct{}{
	"DefaultUserGroup":               {},
	"AutomaticDisableChannelEnabled": {},
	"AutomaticEnableChannelEnabled":  {},
	"BillingOfficialMarkup":          {},
}

type Option struct {
	Key   string `json:"key" gorm:"primaryKey"`
	Value string `json:"value"`
}

func (Option) TableName() string {
	return SystemSettingsTableName
}

func AllOption() ([]*Option, error) {
	return mustOptionRepo().AllOption()
}

func InitOptionMap() {
	config.OptionMapRWMutex.Lock()
	config.OptionMap = make(map[string]string)
	config.OptionMap["PasswordLoginEnabled"] = strconv.FormatBool(config.PasswordLoginEnabled)
	config.OptionMap["PasswordRegisterEnabled"] = strconv.FormatBool(config.PasswordRegisterEnabled)
	config.OptionMap["RegisterEnabled"] = strconv.FormatBool(config.RegisterEnabled)
	config.OptionMap["LogConsumeEnabled"] = strconv.FormatBool(config.LogConsumeEnabled)
	config.OptionMap["FXAutoSyncEnabled"] = strconv.FormatBool(config.FXAutoSyncEnabled)
	config.OptionMap["FXAutoSyncIntervalSeconds"] = strconv.Itoa(config.FXAutoSyncIntervalSeconds)
	config.OptionMap["FXAutoSyncProvider"] = config.FXAutoSyncProvider
	config.OptionMap["FXAutoSyncLastRunAt"] = strconv.FormatInt(config.FXAutoSyncLastRunAt, 10)
	config.OptionMap["FXAutoSyncLastSuccessAt"] = strconv.FormatInt(config.FXAutoSyncLastSuccessAt, 10)
	config.OptionMap["FXAutoSyncLastError"] = config.FXAutoSyncLastError
	config.OptionMap["FXAutoSyncConsecutiveFailures"] = strconv.Itoa(config.FXAutoSyncConsecutiveFailures)
	config.OptionMap["ChannelBillingAutoRefreshEnabled"] = strconv.FormatBool(config.ChannelBillingAutoRefreshEnabled)
	config.OptionMap["ChannelBillingAutoRefreshIntervalSeconds"] = strconv.Itoa(config.ChannelBillingAutoRefreshIntervalSeconds)
	config.OptionMap["ChannelBillingAutoRefreshLastRunAt"] = strconv.FormatInt(config.ChannelBillingAutoRefreshLastRunAt, 10)
	config.OptionMap["BillingTargetMargin"] = strconv.FormatFloat(config.BillingTargetMargin, 'f', -1, 64)
	config.OptionMap["BillingRiskBuffer"] = strconv.FormatFloat(config.BillingRiskBuffer, 'f', -1, 64)
	config.OptionMap["BillingServiceCostRateFloorEnabled"] = strconv.FormatBool(config.BillingServiceCostRateFloorEnabled)
	config.OptionMap["BillingServiceCostRateFloorTTLSeconds"] = strconv.FormatInt(config.BillingServiceCostRateFloorTTLSeconds, 10)
	config.OptionMap["ChannelDisableThreshold"] = strconv.FormatFloat(config.ChannelDisableThreshold, 'f', -1, 64)
	config.OptionMap["SMTPServer"] = ""
	config.OptionMap["SMTPFrom"] = ""
	config.OptionMap["SMTPPort"] = strconv.Itoa(config.SMTPPort)
	config.OptionMap["SMTPAccount"] = ""
	config.OptionMap["SMTPToken"] = ""
	config.OptionMap["Notice"] = ""
	config.OptionMap["About"] = ""
	config.OptionMap["HomePageContent"] = ""
	config.OptionMap["Footer"] = config.Footer
	config.OptionMap["SystemName"] = config.SystemName
	config.OptionMap["Logo"] = config.Logo
	config.OptionMap["ChatLink"] = config.ChatLink
	config.OptionMap["NewUserRewardTopupPlanID"] = config.NewUserRewardTopupPlanID
	config.OptionMap["InviterRewardTopupPlanID"] = config.InviterRewardTopupPlanID
	config.OptionMap["QuotaRemindThreshold"] = strconv.FormatInt(config.QuotaRemindThreshold, 10)
	config.OptionMap["PreConsumedQuota"] = strconv.FormatInt(config.PrechargeReserveTokens, 10)
	config.OptionMap["QuotaPerUnit"] = strconv.FormatFloat(config.YYCPerUSD, 'f', -1, 64)
	config.OptionMap["RetryTimes"] = strconv.Itoa(config.RetryTimes)
	config.OptionMapRWMutex.Unlock()
	loadOptionsFromDatabase()
	if err := syncGroupRuntimeCachesWithDB(DB); err != nil {
		logger.SysError("failed to sync group runtime caches from groups table: " + err.Error())
	}
	if err := SyncBillingCurrencyCatalogWithDB(DB); err != nil {
		logger.SysError("failed to sync billing currencies from database: " + err.Error())
	}
}

func loadOptionsFromDatabase() {
	options, _ := AllOption()
	for _, option := range options {
		err := UpdateOptionMap(option.Key, option.Value)
		if err != nil {
			logger.SysError("failed to update option map: " + err.Error())
		}
	}
}

func SyncOptions(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		logger.SysLog("syncing system settings from database")
		loadOptionsFromDatabase()
		if err := syncGroupRuntimeCachesWithDB(DB); err != nil {
			logger.SysError("failed to sync group runtime caches from groups table: " + err.Error())
		}
		if err := SyncBillingCurrencyCatalogWithDB(DB); err != nil {
			logger.SysError("failed to sync billing currencies from database: " + err.Error())
		}
	}
}

func UpdateOption(key string, value string) error {
	normalizedKey := strings.TrimSpace(key)
	if normalizedKey == "QuotaPerUnit" {
		return fmt.Errorf("YYC 记账基准固定，不能通过选项修改")
	}
	if normalizedKey == "PreConsumedQuota" {
		n, err := parseReserveTokens(value)
		if err != nil {
			return err
		}
		value = strconv.FormatInt(n, 10)
	}
	if _, ok := deprecatedRewardOptionKeys[normalizedKey]; ok {
		if DB != nil {
			if err := DB.Where("key = ?", normalizedKey).Delete(&Option{}).Error; err != nil {
				return err
			}
		}
		return UpdateOptionMap(normalizedKey, "")
	}
	if _, ok := deprecatedOptionKeys[normalizedKey]; ok {
		if DB != nil {
			if err := DB.Where("key = ?", normalizedKey).Delete(&Option{}).Error; err != nil {
				return err
			}
		}
		return UpdateOptionMap(normalizedKey, "")
	}
	return mustOptionRepo().UpdateOption(normalizedKey, value)
}

func normalizeBillingFloatOption(value string, fallback float64, minValue float64, maxValue float64) float64 {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		parsed = fallback
	}
	if parsed < minValue {
		return minValue
	}
	if parsed > maxValue {
		return maxValue
	}
	return parsed
}

func parseReserveTokens(value string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || n < 0 || n > yycJavaScriptSafeIntegerMax {
		return 0, fmt.Errorf("预留词元数必须是非负安全整数")
	}
	return n, nil
}

func UpdateOptionMap(key string, value string) (err error) {
	config.OptionMapRWMutex.Lock()
	defer config.OptionMapRWMutex.Unlock()
	switch key {
	case "WalletLoginEnabled", "WalletAutoRegisterEnabled", "WalletAllowedChains", "AutoRegisterEnabled", "Theme",
		"ServerAddress", "TopUpLink", "TopUpSignSecret", "TopUpCallbackToken":
		delete(config.OptionMap, key)
		return nil
	}
	if _, ok := deprecatedOptionKeys[key]; ok {
		delete(config.OptionMap, key)
		return nil
	}
	if _, ok := deprecatedRewardOptionKeys[key]; ok {
		delete(config.OptionMap, key)
		return nil
	}
	// Retain the public key while ignoring any stale persisted override.
	if key == "QuotaPerUnit" {
		config.OptionMap[key] = strconv.FormatFloat(config.YYCPerUSD, 'f', -1, 64)
		return nil
	}
	if key == "PreConsumedQuota" {
		n, parseErr := parseReserveTokens(value)
		if parseErr != nil {
			return parseErr
		}
		config.PrechargeReserveTokens = n
		value = strconv.FormatInt(n, 10)
	}
	config.OptionMap[key] = value
	if strings.HasSuffix(key, "Enabled") {
		boolValue := value == "true"
		switch key {
		case "PasswordRegisterEnabled":
			config.PasswordRegisterEnabled = boolValue
		case "PasswordLoginEnabled":
			config.PasswordLoginEnabled = boolValue
		case "RegisterEnabled":
			config.RegisterEnabled = boolValue
		case "LogConsumeEnabled":
			config.LogConsumeEnabled = boolValue
		case "FXAutoSyncEnabled":
			config.FXAutoSyncEnabled = boolValue
		case "ChannelBillingAutoRefreshEnabled":
			config.ChannelBillingAutoRefreshEnabled = boolValue
		}
	}
	switch key {
	case "SMTPServer":
		config.SMTPServer = value
	case "SMTPPort":
		intValue, _ := strconv.Atoi(value)
		config.SMTPPort = intValue
	case "SMTPAccount":
		config.SMTPAccount = value
	case "SMTPFrom":
		config.SMTPFrom = value
	case "SMTPToken":
		config.SMTPToken = value
	case "Footer":
		config.Footer = value
	case "SystemName":
		config.SystemName = value
	case "Logo":
		config.Logo = value
	case "ChatLink":
		config.ChatLink = strings.TrimSpace(value)
		config.OptionMap[key] = config.ChatLink
	case "NewUserRewardTopupPlanID":
		config.NewUserRewardTopupPlanID = strings.TrimSpace(value)
	case "InviterRewardTopupPlanID":
		config.InviterRewardTopupPlanID = strings.TrimSpace(value)
	case "QuotaRemindThreshold":
		config.QuotaRemindThreshold, _ = strconv.ParseInt(value, 10, 64)
	case "RetryTimes":
		limit, _ := strconv.Atoi(value)
		if limit < 0 {
			limit = 0
			config.OptionMap[key] = strconv.Itoa(limit)
		}
		config.RetryTimes = limit
	case "FXAutoSyncIntervalSeconds":
		interval, _ := strconv.Atoi(value)
		if interval < 60 {
			interval = 60
			config.OptionMap[key] = strconv.Itoa(interval)
		}
		config.FXAutoSyncIntervalSeconds = interval
	case "FXAutoSyncProvider":
		provider := strings.TrimSpace(value)
		if provider == "" {
			provider = "frankfurter"
			config.OptionMap[key] = provider
		}
		config.FXAutoSyncProvider = provider
	case "FXAutoSyncLastRunAt":
		config.FXAutoSyncLastRunAt, _ = strconv.ParseInt(value, 10, 64)
	case "FXAutoSyncLastSuccessAt":
		config.FXAutoSyncLastSuccessAt, _ = strconv.ParseInt(value, 10, 64)
	case "FXAutoSyncLastError":
		config.FXAutoSyncLastError = strings.TrimSpace(value)
	case "FXAutoSyncConsecutiveFailures":
		failures, _ := strconv.Atoi(value)
		if failures < 0 {
			failures = 0
			config.OptionMap[key] = strconv.Itoa(failures)
		}
		config.FXAutoSyncConsecutiveFailures = failures
	case "ChannelBillingAutoRefreshIntervalSeconds":
		interval, _ := strconv.Atoi(value)
		if interval < 60 {
			interval = 60
			config.OptionMap[key] = strconv.Itoa(interval)
		}
		config.ChannelBillingAutoRefreshIntervalSeconds = interval
	case "ChannelBillingAutoRefreshLastRunAt":
		config.ChannelBillingAutoRefreshLastRunAt, _ = strconv.ParseInt(value, 10, 64)
	case "BillingTargetMargin":
		config.BillingTargetMargin = normalizeBillingFloatOption(value, 0, 0, 0.95)
		config.OptionMap[key] = strconv.FormatFloat(config.BillingTargetMargin, 'f', -1, 64)
	case "BillingRiskBuffer":
		config.BillingRiskBuffer = normalizeBillingFloatOption(value, 0, 0, 100)
		config.OptionMap[key] = strconv.FormatFloat(config.BillingRiskBuffer, 'f', -1, 64)
	case "BillingServiceCostRateFloorEnabled":
		config.BillingServiceCostRateFloorEnabled = value == "true"
		config.OptionMap[key] = strconv.FormatBool(config.BillingServiceCostRateFloorEnabled)
	case "BillingServiceCostRateFloorTTLSeconds":
		ttl, _ := strconv.ParseInt(value, 10, 64)
		if ttl < 0 {
			ttl = 0
		}
		config.BillingServiceCostRateFloorTTLSeconds = ttl
		config.OptionMap[key] = strconv.FormatInt(ttl, 10)
	case "ChannelDisableThreshold":
		config.ChannelDisableThreshold, _ = strconv.ParseFloat(value, 64)
	}
	return err
}
