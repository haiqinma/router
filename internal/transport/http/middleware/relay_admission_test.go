package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/ctxkey"
)

func setupRelayAdmissionTest(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousClient, previousEnabled := common.RDB, common.RedisEnabled
	previousLimits := [5]int{
		config.ModelAPIUserRPM,
		config.ModelAPIUserConcurrency,
		config.ModelAPITokenRPM,
		config.ModelAPITokenConcurrency,
		config.ModelAPIConcurrencyLeaseSeconds,
	}
	common.RDB, common.RedisEnabled = client, true
	config.ModelAPIUserRPM = 0
	config.ModelAPIUserConcurrency = 0
	config.ModelAPITokenRPM = 0
	config.ModelAPITokenConcurrency = 0
	config.ModelAPIConcurrencyLeaseSeconds = 6
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousClient, previousEnabled
		config.ModelAPIUserRPM = previousLimits[0]
		config.ModelAPIUserConcurrency = previousLimits[1]
		config.ModelAPITokenRPM = previousLimits[2]
		config.ModelAPITokenConcurrency = previousLimits[3]
		config.ModelAPIConcurrencyLeaseSeconds = previousLimits[4]
		_ = client.Close()
	})
	return server, client
}

func newRelayAdmissionTestEngine(handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/responses",
		func(c *gin.Context) {
			c.Set(ctxkey.Id, "user-1")
			c.Set(ctxkey.TokenId, c.GetHeader("X-Test-Token"))
			c.Set(ctxkey.TokenRPMLimit, parseAdmissionTestHeader(c.GetHeader("X-Test-Token-RPM")))
			c.Set(ctxkey.TokenConcurrencyLimit, parseAdmissionTestHeader(c.GetHeader("X-Test-Token-Concurrency")))
			c.Next()
		},
		RelayAdmissionLimit(),
		handler,
	)
	return engine
}

func parseAdmissionTestHeader(value string) int64 {
	parsed, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	return parsed
}

func relayAdmissionTestRequest(engine *gin.Engine, token string, limits map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"test"}`))
	request.Header.Set("X-Test-Token", token)
	for name, value := range limits {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func TestRelayAdmissionLimitsSlidingWindowAcrossTokenScopes(t *testing.T) {
	server, _ := setupRelayAdmissionTest(t)
	config.ModelAPIUserRPM = 2
	var admitted atomic.Int64
	engine := newRelayAdmissionTestEngine(func(c *gin.Context) {
		admitted.Add(1)
		c.Status(http.StatusOK)
	})
	limit := map[string]string{"X-Test-Token-RPM": "1"}

	if got := relayAdmissionTestRequest(engine, "token-a", limit); got.Code != http.StatusOK {
		t.Fatalf("first token-a request status=%d, want 200", got.Code)
	}
	denied := relayAdmissionTestRequest(engine, "token-a", limit)
	if denied.Code != http.StatusTooManyRequests || denied.Header().Get("Retry-After") == "" {
		t.Fatalf("second token-a request status=%d Retry-After=%q, want 429 and Retry-After", denied.Code, denied.Header().Get("Retry-After"))
	}
	var errorEnvelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(denied.Body.Bytes(), &errorEnvelope); err != nil || errorEnvelope.Error.Code != "rate_limit_exceeded" {
		t.Fatalf("unexpected rate-limit error response: body=%s err=%v", denied.Body.String(), err)
	}
	if got := relayAdmissionTestRequest(engine, "token-b", limit); got.Code != http.StatusOK {
		t.Fatalf("token RPM denial consumed a user RPM slot, next token status=%d", got.Code)
	}
	userDenied := relayAdmissionTestRequest(engine, "token-c", limit)
	if userDenied.Code != http.StatusTooManyRequests {
		t.Fatalf("user RPM status=%d, want 429", userDenied.Code)
	}
	if admitted.Load() != 2 {
		t.Fatalf("handler admitted %d requests, want 2", admitted.Load())
	}

	server.FastForward(61 * time.Second)
	if got := relayAdmissionTestRequest(engine, "token-c", limit); got.Code != http.StatusOK {
		t.Fatalf("user RPM did not recover after sliding window elapsed: status=%d", got.Code)
	}
}

func TestRelayAdmissionUserConcurrencyIsSharedAndReleased(t *testing.T) {
	setupRelayAdmissionTest(t)
	config.ModelAPIUserRPM = 2
	config.ModelAPIUserConcurrency = 1
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	engine := newRelayAdmissionTestEngine(func(c *gin.Context) {
		if c.GetHeader("X-Test-Hold") == "true" {
			started <- struct{}{}
			<-release
		}
		c.Status(http.StatusOK)
	})
	firstResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstResult <- relayAdmissionTestRequest(engine, "token-a", map[string]string{"X-Test-Hold": "true"})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not enter its handler")
	}
	if denied := relayAdmissionTestRequest(engine, "token-b", nil); denied.Code != http.StatusTooManyRequests {
		t.Fatalf("a second token bypassed the shared user concurrency limit: status=%d", denied.Code)
	}
	close(release)
	select {
	case result := <-firstResult:
		if result.Code != http.StatusOK {
			t.Fatalf("first request status=%d, want 200", result.Code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not finish after release")
	}
	if got := relayAdmissionTestRequest(engine, "token-b", nil); got.Code != http.StatusOK {
		t.Fatalf("user concurrency slot remained occupied after request completion: status=%d", got.Code)
	}
}

func TestRelayAdmissionTokenConcurrencyIsIsolated(t *testing.T) {
	setupRelayAdmissionTest(t)
	config.ModelAPIUserConcurrency = 2
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	engine := newRelayAdmissionTestEngine(func(c *gin.Context) {
		if c.GetHeader("X-Test-Hold") == "true" {
			started <- struct{}{}
			<-release
		}
		c.Status(http.StatusOK)
	})
	tokenA := map[string]string{
		"X-Test-Token-Concurrency": "1",
		"X-Test-Hold":              "true",
	}
	firstResult := make(chan *httptest.ResponseRecorder, 1)
	go func() { firstResult <- relayAdmissionTestRequest(engine, "token-a", tokenA) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("token-a request did not enter its handler")
	}
	if denied := relayAdmissionTestRequest(engine, "token-a", map[string]string{"X-Test-Token-Concurrency": "1"}); denied.Code != http.StatusTooManyRequests {
		t.Fatalf("token-a exceeded its own concurrency limit: status=%d", denied.Code)
	}
	if allowed := relayAdmissionTestRequest(engine, "token-b", map[string]string{"X-Test-Token-Concurrency": "1"}); allowed.Code != http.StatusOK {
		t.Fatalf("token-a occupancy blocked an independent token: status=%d", allowed.Code)
	}
	close(release)
	select {
	case result := <-firstResult:
		if result.Code != http.StatusOK {
			t.Fatalf("first token-a request status=%d, want 200", result.Code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first token-a request did not finish after release")
	}
	if got := relayAdmissionTestRequest(engine, "token-a", map[string]string{"X-Test-Token-Concurrency": "1"}); got.Code != http.StatusOK {
		t.Fatalf("token-a slot remained occupied after request completion: status=%d", got.Code)
	}
}

func TestRelayAdmissionExpiredLeaseCannotBeRenewed(t *testing.T) {
	server, client := setupRelayAdmissionTest(t)
	const key = "router:relay-admission:v1:concurrency:user:user-1"
	const member = "expired-request:user"
	reserved, err := reserveRelayConcurrencyLease.Run(context.Background(), client, []string{key}, 1, 1000, member).Int()
	if err != nil || reserved != 1 {
		t.Fatalf("reserve lease returned %d, %v", reserved, err)
	}
	server.FastForward(2 * time.Second)
	renewed, err := renewRelayConcurrencyLease.Run(context.Background(), client, []string{key}, 1000, member).Int()
	if err != nil || renewed != 0 {
		t.Fatalf("expired lease renewal returned %d, %v, want 0 without error", renewed, err)
	}
}

func TestRelayAdmissionFailsClosedWhenRedisIsUnavailable(t *testing.T) {
	_, client := setupRelayAdmissionTest(t)
	config.ModelAPIUserRPM = 1
	if err := client.Close(); err != nil {
		t.Fatalf("close Redis test client: %v", err)
	}
	engine := newRelayAdmissionTestEngine(func(c *gin.Context) { c.Status(http.StatusOK) })
	response := relayAdmissionTestRequest(engine, "token-a", nil)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("Redis outage status=%d, want 503", response.Code)
	}
}

func TestRelayAdmissionKeepsInFlightRequestWhenLeaseRenewalFails(t *testing.T) {
	server, _ := setupRelayAdmissionTest(t)
	config.ModelAPIUserConcurrency = 1
	config.ModelAPIConcurrencyLeaseSeconds = 6
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRequest := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseRequest()
	handlerExited := make(chan error, 1)
	engine := newRelayAdmissionTestEngine(func(c *gin.Context) {
		requestContext := c.Request.Context()
		started <- struct{}{}
		select {
		case <-release:
		case <-requestContext.Done():
		}
		handlerExited <- requestContext.Err()
		c.Status(http.StatusOK)
	})
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- relayAdmissionTestRequest(engine, "lease-fallback-token", nil) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not enter the handler")
	}

	server.Close()
	// The six-second lease is renewed every two seconds. Allow that renewal to
	// fail, then verify the admitted request remains alive until explicitly released.
	time.Sleep(2300 * time.Millisecond)
	select {
	case err := <-handlerExited:
		t.Fatalf("in-flight request ended during a Redis lease renewal failure, context error=%v", err)
	default:
	}

	releaseRequest()
	select {
	case handlerErr := <-handlerExited:
		if handlerErr != nil {
			t.Fatalf("request context was canceled during Redis fallback: %v", handlerErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not finish after releasing the upstream response")
	}
	select {
	case response := <-result:
		if response.Code != http.StatusOK {
			t.Fatalf("in-flight request status=%d, want 200", response.Code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("admitted request did not return after the upstream response was released")
	}
}
