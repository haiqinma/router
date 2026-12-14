package controller

import (
	"context"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/logger"
	dbmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/model"
)

const (
	runtimeCapabilityFailureWindow    = time.Minute
	runtimeCapabilityFailureThreshold = 5
)

var addEndpointFailure = redis.NewScript(`
local n = redis.call("INCR", KEYS[1])
if n == 1 then redis.call("EXPIRE", KEYS[1], ARGV[1]) end
if n >= tonumber(ARGV[2]) then redis.call("DEL", KEYS[1]) end
return n
`)

func runtimeCapabilityFailureKey(channelID string, modelName string, endpoint string) string {
	normalizedChannelID := strings.TrimSpace(channelID)
	normalizedModelName := strings.TrimSpace(modelName)
	normalizedEndpoint := dbmodel.NormalizeRequestedChannelModelEndpoint(endpoint)
	if normalizedChannelID == "" || normalizedModelName == "" || normalizedEndpoint == "" {
		return ""
	}
	return "router:endpoint_failures:" + normalizedChannelID + "::" + normalizedModelName + "::" + normalizedEndpoint
}

func clearRuntimeCapabilityFailureWindow(channelID string, modelName string, endpoint string) {
	key := runtimeCapabilityFailureKey(channelID, modelName, endpoint)
	if key == "" {
		return
	}
	if err := common.RedisDel(key); err != nil {
		logger.SysWarnf("clear endpoint failure window: %v", err)
	}
}

func recordRuntimeCapabilityFailureWindow(channelID, modelName, endpoint string) (int, bool) {
	key := runtimeCapabilityFailureKey(channelID, modelName, endpoint)
	if key == "" {
		return 0, false
	}
	if common.RDB == nil {
		logger.SysError("endpoint failure window requires Redis")
		return 0, false
	}
	n, err := addEndpointFailure.Run(context.Background(), common.RDB, []string{key}, int(runtimeCapabilityFailureWindow.Seconds()), runtimeCapabilityFailureThreshold).Int()
	if err != nil {
		logger.SysWarnf("record endpoint failure: %v", err)
		return 0, false
	}
	return n, n >= runtimeCapabilityFailureThreshold
}

func shouldTrackRuntimeCapabilityFailure(err *model.ErrorWithStatusCode) bool {
	if err == nil {
		return false
	}
	if isRelayCapabilityError(err) || isUpstreamQuotaRelayError(err) || isLocalQuotaRelayError(err) {
		return false
	}
	return isTransientUpstreamRelayError(err)
}
