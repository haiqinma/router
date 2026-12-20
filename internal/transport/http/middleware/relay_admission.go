package middleware

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/common/random"
	"github.com/yeying-community/router/internal/relay/outputlimit"
)

const relayAdmissionRPMWindow = time.Minute

var reserveRelayRPMRequest = redis.NewScript(`
local limit = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local member = ARGV[3]
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
if redis.call('ZCARD', KEYS[1]) >= limit then
  local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
  local retry = math.ceil((tonumber(oldest[2]) + window - now) / 1000)
  if retry < 1 then retry = 1 end
  return -retry
end
redis.call('ZADD', KEYS[1], now, member)
redis.call('PEXPIRE', KEYS[1], window)
return 1`)

var reserveRelayConcurrencyLease = redis.NewScript(`
local limit = tonumber(ARGV[1])
local lease = tonumber(ARGV[2])
local member = ARGV[3]
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZCARD', KEYS[1]) >= limit then return 0 end
redis.call('ZADD', KEYS[1], now + lease, member)
redis.call('PEXPIRE', KEYS[1], lease * 2)
return 1`)

var renewRelayConcurrencyLease = redis.NewScript(`
local lease = tonumber(ARGV[1])
local member = ARGV[2]
local score = redis.call('ZSCORE', KEYS[1], member)
if not score then return 0 end
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
if tonumber(score) <= now then
  redis.call('ZREM', KEYS[1], member)
  if redis.call('ZCARD', KEYS[1]) == 0 then redis.call('DEL', KEYS[1]) end
  return 0
end
redis.call('ZADD', KEYS[1], now + lease, member)
redis.call('PEXPIRE', KEYS[1], lease * 2)
return 1`)

var removeRelayAdmissionMember = redis.NewScript(`
redis.call('ZREM', KEYS[1], ARGV[1])
if redis.call('ZCARD', KEYS[1]) == 0 then redis.call('DEL', KEYS[1]) end
return 1`)

type relayAdmissionReservation struct {
	key    string
	member string
}

func RelayAdmissionLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := strings.TrimSpace(c.GetString(ctxkey.Id))
		tokenID := strings.TrimSpace(c.GetString(ctxkey.TokenId))
		userRPM := int64(config.ModelAPIUserRPM)
		tokenRPM := relayAdmissionContextLimit(c, ctxkey.TokenRPMLimit)
		userConcurrency := int64(config.ModelAPIUserConcurrency)
		tokenConcurrency := relayAdmissionContextLimit(c, ctxkey.TokenConcurrencyLimit)
		userOutputTPS := int64(config.ModelAPIUserOutputTPS)
		tokenOutputTPS := relayAdmissionContextLimit(c, ctxkey.TokenOutputTPSLimit)
		if userRPM <= 0 && tokenRPM <= 0 && userConcurrency <= 0 && tokenConcurrency <= 0 && userOutputTPS <= 0 && tokenOutputTPS <= 0 {
			c.Next()
			return
		}
		if userID == "" || tokenID == "" {
			abortRelayAdmission(c, http.StatusUnauthorized, "invalid_request_error", "invalid_api_token", "有效的 API Token 身份不可用")
			return
		}
		limiter := outputlimit.New(userID, tokenID, userOutputTPS, tokenOutputTPS, c.GetString(ctxkey.RequestModel))
		c.Set(outputlimit.ContextKey, limiter)
		releaseLocalConcurrency, locallyAllowed := outputlimit.ReserveLocalConcurrency(userID, tokenID, userConcurrency, tokenConcurrency)
		if !locallyAllowed {
			c.Header("Retry-After", "1")
			abortRelayAdmissionLimited(c, "模型调用并发数已达上限，请稍后重试")
			return
		}
		defer releaseLocalConcurrency()
		if common.RDB == nil {
			if userRPM > 0 || tokenRPM > 0 || userConcurrency > 0 || tokenConcurrency > 0 {
				abortRelayAdmissionUnavailable(c)
				return
			}
		}

		requestID := random.GetUUID()
		rpmReservations := make([]relayAdmissionReservation, 0, 2)
		reserveRPM := func(scope string, identity string, limit int64) bool {
			if limit <= 0 {
				return true
			}
			key := "router:relay-admission:v1:rpm:" + scope + ":" + identity
			member := requestID + ":" + scope
			allowed, err := reserveRelayRPMRequest.Run(
				c.Request.Context(), common.RDB, []string{key}, limit, relayAdmissionRPMWindow.Milliseconds(), member,
			).Int()
			if err != nil {
				logger.Errorf(c.Request.Context(), "relay RPM reservation failed scope=%s err=%q", scope, err.Error())
				abortRelayAdmissionUnavailable(c)
				return false
			}
			if allowed < 0 {
				c.Header("Retry-After", strconv.FormatInt(int64(-allowed), 10))
				abortRelayAdmissionLimited(c, "模型调用频率已达上限，请稍后重试")
				return false
			}
			rpmReservations = append(rpmReservations, relayAdmissionReservation{key: key, member: member})
			return true
		}
		rollbackRPM := func() {
			for _, reservation := range rpmReservations {
				if _, err := removeRelayAdmissionMember.Run(
					context.Background(), common.RDB, []string{reservation.key}, reservation.member,
				).Result(); err != nil {
					logger.Errorf(c.Request.Context(), "relay RPM rollback failed scope_key=%s err=%q", reservation.key, err.Error())
				}
			}
		}
		if !reserveRPM("user", userID, userRPM) {
			return
		}
		if !reserveRPM("token", tokenID, tokenRPM) {
			rollbackRPM()
			return
		}

		leaseSeconds := config.ModelAPIConcurrencyLeaseSeconds
		if leaseSeconds < 5 {
			leaseSeconds = 120
		}
		leaseDuration := time.Duration(leaseSeconds) * time.Second
		leaseReservations := make([]relayAdmissionReservation, 0, 2)
		reserveLease := func(scope string, identity string, limit int64) bool {
			if limit <= 0 {
				return true
			}
			key := "router:relay-admission:v1:concurrency:" + scope + ":" + identity
			member := requestID + ":" + scope
			allowed, err := reserveRelayConcurrencyLease.Run(
				c.Request.Context(), common.RDB, []string{key}, limit, leaseDuration.Milliseconds(), member,
			).Int()
			if err != nil {
				logger.Errorf(c.Request.Context(), "relay concurrency reservation failed scope=%s err=%q", scope, err.Error())
				abortRelayAdmissionUnavailable(c)
				return false
			}
			if allowed == 0 {
				c.Header("Retry-After", "1")
				abortRelayAdmissionLimited(c, "模型调用并发数已达上限，请稍后重试")
				return false
			}
			leaseReservations = append(leaseReservations, relayAdmissionReservation{key: key, member: member})
			return true
		}
		releaseLeases := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			for _, reservation := range leaseReservations {
				if _, err := removeRelayAdmissionMember.Run(ctx, common.RDB, []string{reservation.key}, reservation.member).Result(); err != nil {
					logger.Errorf(ctx, "relay concurrency release failed scope_key=%s err=%q", reservation.key, err.Error())
				}
			}
		}
		if !reserveLease("user", userID, userConcurrency) {
			releaseLeases()
			rollbackRPM()
			return
		}
		if !reserveLease("token", tokenID, tokenConcurrency) {
			releaseLeases()
			rollbackRPM()
			return
		}

		originalRequest := c.Request
		requestContext, cancelRequest := context.WithCancel(originalRequest.Context())
		c.Request = originalRequest.WithContext(requestContext)
		renewalContext, cancelRenewal := context.WithCancel(requestContext)
		stopRenewal := make(chan struct{})
		renewalDone := make(chan struct{})
		if len(leaseReservations) > 0 {
			go func() {
				defer close(renewalDone)
				maintainRelayConcurrencyLeases(
					renewalContext, stopRenewal, limiter, leaseReservations, leaseDuration,
				)
			}()
		} else {
			close(renewalDone)
		}
		defer func() {
			close(stopRenewal)
			cancelRenewal()
			<-renewalDone
			releaseLeases()
			c.Request = originalRequest
			cancelRequest()
		}()
		c.Next()
	}
}

func relayAdmissionContextLimit(c *gin.Context, key string) int64 {
	value, exists := c.Get(key)
	if !exists {
		return 0
	}
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case int32:
		return int64(typed)
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return parsed
	default:
		return 0
	}
}

func maintainRelayConcurrencyLeases(
	requestContext context.Context,
	stop <-chan struct{},
	limiter *outputlimit.Limiter,
	reservations []relayAdmissionReservation,
	lease time.Duration,
) {
	interval := lease / 3
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-requestContext.Done():
			return
		case <-ticker.C:
			for _, reservation := range reservations {
				renewed, err := renewRelayConcurrencyLease.Run(
					requestContext,
					common.RDB,
					[]string{reservation.key},
					lease.Milliseconds(),
					reservation.member,
				).Int()
				if err != nil || renewed != 1 {
					logger.Errorf(requestContext, "relay concurrency lease renewal failed scope_key=%s renewed=%d err=%v", reservation.key, renewed, err)
					limiter.DegradeToLocal(requestContext, "concurrency_lease_renewal_failed")
					return
				}
			}
		}
	}
}

func abortRelayAdmissionLimited(c *gin.Context, message string) {
	c.Set(ctxkey.RelayErrorType, "rate_limit_error")
	c.Set(ctxkey.RelayErrorCode, "rate_limit_exceeded")
	abortWithMessage(c, http.StatusTooManyRequests, message)
}

func abortRelayAdmissionUnavailable(c *gin.Context) {
	c.Set(ctxkey.RelayErrorType, "server_error")
	c.Set(ctxkey.RelayErrorCode, "rate_limit_storage_unavailable")
	abortWithMessage(c, http.StatusServiceUnavailable, "模型调用准入暂时不可用，请稍后重试")
}

func abortRelayAdmission(c *gin.Context, status int, errorType string, errorCode string, message string) {
	c.Set(ctxkey.RelayErrorType, errorType)
	c.Set(ctxkey.RelayErrorCode, errorCode)
	abortWithMessage(c, status, message)
}
