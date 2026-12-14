package middleware

import (
	"net/http"

	"github.com/go-redis/redis/v8"

	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/config"
)

// Use Redis time so all instances count the same sliding window. The list
// retains at most the last limit accepted timestamps, including duplicates.
var takeRateLimitSlot = redis.NewScript(`
local limit, window = tonumber(ARGV[1]), tonumber(ARGV[2])
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local oldest = redis.call('LINDEX', KEYS[1], limit - 1)
if oldest and now - tonumber(oldest) < window * 1000 then return 0 end
redis.call('LPUSH', KEYS[1], now)
redis.call('LTRIM', KEYS[1], 0, limit - 1)
redis.call('EXPIRE', KEYS[1], window)
return 1`)

func rateLimitFactory(maxRequests int, duration int64, mark string) gin.HandlerFunc {
	if maxRequests <= 0 || duration <= 0 || config.DebugEnabled {
		return func(c *gin.Context) { c.Next() }
	}
	return func(c *gin.Context) {
		if common.RDB == nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		key := "rateLimit:v2:" + mark + ":" + c.ClientIP()
		ok, err := takeRateLimitSlot.Run(c.Request.Context(), common.RDB, []string{key}, maxRequests, duration).Int()
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
		} else if ok == 0 {
			c.AbortWithStatus(http.StatusTooManyRequests)
		}
	}
}

func GlobalWebRateLimit() func(c *gin.Context) {
	return rateLimitFactory(config.GlobalWebRateLimitNum, config.GlobalWebRateLimitDuration, "GW")
}

func GlobalAPIRateLimit() func(c *gin.Context) {
	return rateLimitFactory(config.GlobalApiRateLimitNum, config.GlobalApiRateLimitDuration, "GA")
}

func CriticalRateLimit() func(c *gin.Context) {
	return rateLimitFactory(config.CriticalRateLimitNum, config.CriticalRateLimitDuration, "CT")
}

func DownloadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(config.DownloadRateLimitNum, config.DownloadRateLimitDuration, "DW")
}

func UploadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(config.UploadRateLimitNum, config.UploadRateLimitDuration, "UP")
}
