package outputlimit

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/logger"
)

const ContextKey = "relay_output_tps_limiter"

type SSEPayloadIterator interface {
	Next() (payload []byte, tokens int, ok bool, err error)
}

type SSEPayloadTransformer func(payload []byte, event, model string, maxTokens int) (SSEPayloadIterator, bool, error)

var streamTransformer = struct {
	sync.RWMutex
	transform SSEPayloadTransformer
}{}

func RegisterSSEPayloadTransformer(transform SSEPayloadTransformer) {
	streamTransformer.Lock()
	streamTransformer.transform = transform
	streamTransformer.Unlock()
}

func TransformSSEPayload(limiter *Limiter, payload []byte, event string, modelNames ...string) (SSEPayloadIterator, bool, error) {
	if limiter == nil || !limiter.Enabled() {
		return nil, false, nil
	}
	streamTransformer.RLock()
	transform := streamTransformer.transform
	streamTransformer.RUnlock()
	if transform == nil {
		return nil, false, nil
	}
	modelName := limiter.modelName
	if len(modelNames) > 0 && strings.TrimSpace(modelNames[0]) != "" {
		modelName = strings.TrimSpace(modelNames[0])
	}
	return transform(payload, event, modelName, limiter.MaxChunkTokens())
}

// RenderSSEData throttles recognized text deltas from any adapter that writes
// OpenAI-compatible SSE through the shared renderer. It returns true when it
// handled the event, including cancellation after part of a stream was sent.
func RenderSSEData(c *gin.Context, rawData string) bool {
	limiter := FromContext(c)
	if limiter == nil || !limiter.Enabled() {
		return false
	}
	data := strings.TrimSpace(strings.TrimPrefix(rawData, "data: "))
	if data == "" || data == "[DONE]" {
		return false
	}
	var envelope struct {
		Type  string `json:"type"`
		Model string `json:"model"`
	}
	if err := json.Unmarshal([]byte(data), &envelope); err != nil {
		return false
	}
	iterator, limited, err := TransformSSEPayload(limiter, []byte(data), envelope.Type, envelope.Model)
	if err != nil {
		logger.RelayErrorf(c.Request.Context(), "OUTPUT_TPS payload transform failed model=%s err=%q", limiter.modelName, err.Error())
		return false
	}
	if !limited || iterator == nil {
		return false
	}
	for {
		payload, tokens, ok, err := iterator.Next()
		if err != nil {
			logger.RelayErrorf(c.Request.Context(), "OUTPUT_TPS payload iteration failed model=%s err=%q", limiter.modelName, err.Error())
			c.Abort()
			return true
		}
		if !ok {
			return true
		}
		if err := limiter.Wait(c.Request.Context(), tokens); err != nil {
			logger.RelayWarnf(c.Request.Context(), "OUTPUT_TPS stream delivery stopped model=%s err=%q", limiter.modelName, err.Error())
			c.Abort()
			return true
		}
		c.Render(-1, common.CustomEvent{Data: "data: " + string(payload)})
		if c.IsAborted() {
			return true
		}
		c.Writer.Flush()
	}
}

// outputBucketReserve atomically refills and reserves user and Token buckets.
// If either bucket lacks tokens, neither bucket is charged and the caller waits.
var outputBucketReserve = redis.NewScript(`
local count = #KEYS
local rates = {}
local balances = {}
local last = {}
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local cost = tonumber(ARGV[1])
local wait = 0
for i = 1, count do
  local rate = tonumber(ARGV[1 + i])
  local values = redis.call('HMGET', KEYS[i], 'tokens', 'updated_at')
  local tokens = tonumber(values[1])
  local updated = tonumber(values[2])
  if not tokens then tokens = rate end
  if not updated then updated = now end
  tokens = math.min(rate, tokens + math.max(0, now - updated) * rate / 1000)
  rates[i] = rate
  balances[i] = tokens
  last[i] = now
  if tokens < cost then
    wait = math.max(wait, math.ceil((cost - tokens) * 1000 / rate))
  end
end
for i = 1, count do
  local tokens = balances[i]
  if wait == 0 then tokens = tokens - cost end
  redis.call('HSET', KEYS[i], 'tokens', tokens, 'updated_at', last[i])
  redis.call('PEXPIRE', KEYS[i], 3600000)
end
return wait`)

type Limiter struct {
	userID    string
	tokenID   string
	modelName string
	userTPS   int64
	tokenTPS  int64
	localOnly atomic.Bool
	logged    atomic.Bool
}

func New(userID, tokenID string, userTPS, tokenTPS int64, modelNames ...string) *Limiter {
	modelName := ""
	if len(modelNames) > 0 {
		modelName = strings.TrimSpace(modelNames[0])
	}
	return &Limiter{
		userID:    strings.TrimSpace(userID),
		tokenID:   strings.TrimSpace(tokenID),
		modelName: modelName,
		userTPS:   userTPS,
		tokenTPS:  tokenTPS,
	}
}

func FromContext(c *gin.Context) *Limiter {
	if c == nil {
		return nil
	}
	value, exists := c.Get(ContextKey)
	if !exists {
		return nil
	}
	limiter, _ := value.(*Limiter)
	return limiter
}

func (l *Limiter) Enabled() bool {
	return l != nil && (l.userTPS > 0 || l.tokenTPS > 0)
}

// MaxChunkTokens returns the largest output increment that is guaranteed to fit
// within every active one-second burst bucket. Zero means no TPS limit is set.
func (l *Limiter) MaxChunkTokens() int {
	if !l.Enabled() {
		return 0
	}
	max := int64(math.MaxInt64)
	if l.userTPS > 0 && l.userTPS < max {
		max = l.userTPS
	}
	if l.tokenTPS > 0 && l.tokenTPS < max {
		max = l.tokenTPS
	}
	return int(max)
}

func (l *Limiter) DegradeToLocal(ctx context.Context, reason string) {
	if l == nil {
		return
	}
	l.localOnly.Store(true)
	if l.logged.CompareAndSwap(false, true) {
		if l.Enabled() {
			logger.RelayWarnf(ctx, "OUTPUT_TPS degradation=instance_local user_id=%s token_id=%s reason=%s", l.userID, l.tokenID, reason)
		} else {
			logger.RelayWarnf(ctx, "RELAY_ADMISSION degradation=instance_local user_id=%s token_id=%s reason=%s", l.userID, l.tokenID, reason)
		}
	}
}

func (l *Limiter) Wait(ctx context.Context, tokens int) error {
	if l == nil || !l.Enabled() || tokens <= 0 {
		return nil
	}
	// One UTF-8 code point can require several estimated tokens. Reserve its
	// entire cost in capacity-sized batches before the caller emits it, while
	// retaining the same shared user and Token buckets for every reservation.
	capacity := l.MaxChunkTokens()
	for remaining := tokens; remaining > 0; {
		cost := min(remaining, capacity)
		if err := l.waitForCapacity(ctx, cost); err != nil {
			return err
		}
		remaining -= cost
	}
	return nil
}

func (l *Limiter) waitForCapacity(ctx context.Context, tokens int) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if l.localOnly.Load() {
			wait := reserveLocalOutputTokens(l.bucketRequests(), float64(tokens), time.Now())
			if err := sleepContext(ctx, wait); err != nil {
				return err
			}
			if wait <= 0 {
				return nil
			}
			continue
		}
		keys, rates := l.redisBuckets()
		if common.RDB == nil || len(keys) == 0 {
			l.DegradeToLocal(ctx, "redis_unavailable")
			continue
		}
		args := make([]interface{}, 0, len(rates)+1)
		args = append(args, tokens)
		for _, rate := range rates {
			args = append(args, rate)
		}
		waitMS, err := outputBucketReserve.Run(ctx, common.RDB, keys, args...).Int64()
		if err != nil {
			l.DegradeToLocal(ctx, "redis_reservation_failed")
			continue
		}
		if waitMS <= 0 {
			return ctx.Err()
		}
		if err := sleepContext(ctx, time.Duration(waitMS)*time.Millisecond); err != nil {
			return err
		}
	}
}

func (l *Limiter) redisBuckets() ([]string, []int64) {
	keys := make([]string, 0, 2)
	rates := make([]int64, 0, 2)
	if l.userTPS > 0 {
		keys = append(keys, "router:relay-output-tps:v1:user:"+l.userID)
		rates = append(rates, l.userTPS)
	}
	if l.tokenTPS > 0 {
		keys = append(keys, "router:relay-output-tps:v1:token:"+l.tokenID)
		rates = append(rates, l.tokenTPS)
	}
	return keys, rates
}

func (l *Limiter) bucketRequests() []localBucketRequest {
	requests := make([]localBucketRequest, 0, 2)
	if l.userTPS > 0 {
		requests = append(requests, localBucketRequest{key: "user:" + l.userID, rate: float64(l.userTPS)})
	}
	if l.tokenTPS > 0 {
		requests = append(requests, localBucketRequest{key: "token:" + l.tokenID, rate: float64(l.tokenTPS)})
	}
	return requests
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		return nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type localBucketRequest struct {
	key  string
	rate float64
}

type localOutputBucket struct {
	tokens   float64
	updated  time.Time
	lastUsed time.Time
}

var localOutputBuckets = struct {
	sync.Mutex
	buckets     map[string]*localOutputBucket
	lastCleanup time.Time
}{buckets: make(map[string]*localOutputBucket)}

func reserveLocalOutputTokens(requests []localBucketRequest, cost float64, now time.Time) time.Duration {
	localOutputBuckets.Lock()
	defer localOutputBuckets.Unlock()
	wait := time.Duration(0)
	balances := make([]float64, len(requests))
	for i, request := range requests {
		bucket := localOutputBuckets.buckets[request.key]
		if bucket == nil {
			bucket = &localOutputBucket{tokens: request.rate, updated: now, lastUsed: now}
			localOutputBuckets.buckets[request.key] = bucket
		}
		elapsed := now.Sub(bucket.updated).Seconds()
		if elapsed > 0 {
			bucket.tokens = math.Min(request.rate, bucket.tokens+elapsed*request.rate)
			bucket.updated = now
		}
		bucket.lastUsed = now
		balances[i] = bucket.tokens
		if bucket.tokens < cost {
			candidate := time.Duration(math.Ceil((cost - bucket.tokens) / request.rate * float64(time.Second)))
			if candidate > wait {
				wait = candidate
			}
		}
	}
	for i, request := range requests {
		bucket := localOutputBuckets.buckets[request.key]
		if wait == 0 {
			bucket.tokens = balances[i] - cost
		}
	}
	if len(localOutputBuckets.buckets) > 10000 && now.Sub(localOutputBuckets.lastCleanup) >= time.Minute {
		localOutputBuckets.lastCleanup = now
		cutoff := now.Add(-time.Hour)
		checked := 0
		for key, bucket := range localOutputBuckets.buckets {
			if bucket.lastUsed.Before(cutoff) {
				delete(localOutputBuckets.buckets, key)
			}
			checked++
			if checked >= 512 {
				break
			}
		}
	}
	return wait
}

// ReserveLocalConcurrency accounts for admitted requests on this Router instance
// even while their Redis leases remain healthy. The local counter is both a
// process safety ceiling and the fallback capacity guard when an active lease is
// lost during a Redis outage.
func ReserveLocalConcurrency(userID, tokenID string, userLimit, tokenLimit int64) (release func(), allowed bool) {
	requests := make([]localConcurrencyRequest, 0, 2)
	if userLimit > 0 {
		requests = append(requests, localConcurrencyRequest{key: "user:" + strings.TrimSpace(userID), limit: userLimit})
	}
	if tokenLimit > 0 {
		requests = append(requests, localConcurrencyRequest{key: "token:" + strings.TrimSpace(tokenID), limit: tokenLimit})
	}
	if len(requests) == 0 {
		return func() {}, true
	}
	localConcurrencyCounts.Lock()
	defer localConcurrencyCounts.Unlock()
	for _, request := range requests {
		if localConcurrencyCounts.counts[request.key] >= request.limit {
			return func() {}, false
		}
	}
	for _, request := range requests {
		localConcurrencyCounts.counts[request.key]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			localConcurrencyCounts.Lock()
			defer localConcurrencyCounts.Unlock()
			for _, request := range requests {
				if localConcurrencyCounts.counts[request.key] > 1 {
					localConcurrencyCounts.counts[request.key]--
				} else {
					delete(localConcurrencyCounts.counts, request.key)
				}
			}
		})
	}, true
}

type localConcurrencyRequest struct {
	key   string
	limit int64
}

var localConcurrencyCounts = struct {
	sync.Mutex
	counts map[string]int64
}{counts: make(map[string]int64)}
