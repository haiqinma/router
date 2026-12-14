package monitor

import (
	"context"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/internal/admin/model"
)

// Redis orders outcomes from all instances and trims the count window atomically.
var recordMetricSample = redis.NewScript(`
redis.call("RPUSH", KEYS[1], ARGV[1])
redis.call("LTRIM", KEYS[1], -tonumber(ARGV[2]), -1)
redis.call("EXPIRE", KEYS[1], 86400)
if ARGV[1] == "1" then return {0,0} end
local samples = redis.call("LRANGE", KEYS[1], 0, -1)
local successes = 0
for _, sample in ipairs(samples) do
 if sample == "1" then successes = successes + 1 end
end
if #samples >= tonumber(ARGV[2]) and successes / #samples < tonumber(ARGV[3]) then
 redis.call("DEL", KEYS[1])
end
return {#samples, successes}
`)

func Emit(channelID string, selectedStatus int, success bool) {
	if !config.EnableMetric || strings.TrimSpace(channelID) == "" {
		return
	}
	if common.RDB == nil {
		logger.SysError("channel health samples require Redis")
		return
	}
	sample := 0
	if success {
		sample = 1
	}
	window, err := recordMetricSample.Run(context.Background(), common.RDB, []string{"router:metric:" + channelID}, sample, config.MetricQueueSize, config.MetricSuccessRateThreshold).Int64Slice()
	if err != nil {
		logger.SysWarnf("record channel health sample: %v", err)
		return
	}
	if selectedStatus == model.ChannelStatusHalfOpen {
		target := model.ChannelStatusAutoDisabled
		if success {
			target = model.ChannelStatusEnabled
		}
		changeMetricStatus(channelID, selectedStatus, target, float64(sample))
		return
	}
	if selectedStatus == model.ChannelStatusEnabled && window[0] >= int64(config.MetricQueueSize) {
		rate := float64(window[1]) / float64(window[0])
		if rate < config.MetricSuccessRateThreshold {
			changeMetricStatus(channelID, selectedStatus, model.ChannelStatusAutoDisabled, rate)
		}
	}
}

func metricAutoRecoverAfterSeconds() int {
	if config.MetricAutoRecoverAfterSeconds > 0 {
		return config.MetricAutoRecoverAfterSeconds
	}
	return 300
}

func changeMetricStatus(channelID string, from, to int, rate float64) {
	channel, err := model.TransitionMetricCircuit(model.DB, channelID, from, to, rate, metricAutoRecoverAfterSeconds())
	if err != nil {
		logger.SysWarnf("transition metric circuit %s: %v", channelID, err)
		return
	}
	if channel == nil {
		return
	}
	if err := model.RefreshGroupModelChannelsByChannelStatus(channelID, to == model.ChannelStatusEnabled); err != nil {
		logger.SysWarnf("refresh channel routes %s: %v", channelID, err)
	}
	switch to {
	case model.ChannelStatusEnabled:
		go notifyMetricRecovered(channelID, channel.DisplayName())
	case model.ChannelStatusHalfOpen:
		go notifyMetricHalfOpen(channelID, channel.DisplayName())
	case model.ChannelStatusAutoDisabled:
		go notifyMetricDisabled(channelID, rate)
	}
}

func StartMetricMonitor() {
	if !config.EnableMetric || !config.RunsBackgroundWorkers() {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			ids, err := model.ListDueMetricCircuitIDs(model.DB)
			if err != nil {
				logger.SysWarnf("scan due channel circuits: %v", err)
			} else {
				for _, id := range ids {
					changeMetricStatus(id, model.ChannelStatusAutoDisabled, model.ChannelStatusHalfOpen, 0)
				}
			}
			<-ticker.C
		}
	}()
}
