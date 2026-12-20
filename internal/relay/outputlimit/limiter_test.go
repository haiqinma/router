package outputlimit

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
)

func TestLimiterReservesIndivisibleOutputLargerThanBurstCapacity(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(fmt.Sprintf("local=%t", local), func(t *testing.T) {
			setupOutputLimiterTest(t)
			limiter := New(fmt.Sprintf("large-user-%t", local), fmt.Sprintf("large-token-%t", local), 2, 3)
			if local {
				limiter.DegradeToLocal(context.Background(), "test")
			}
			started := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := limiter.Wait(ctx, 3); err != nil {
				t.Fatalf("reserve complete indivisible output cost: %v", err)
			}
			if elapsed := time.Since(started); elapsed < 450*time.Millisecond {
				t.Fatalf("indivisible output cost was undercounted, elapsed %v", elapsed)
			}
		})
	}
}

func TestLimiterCancelsWhileReservingIndivisibleOutput(t *testing.T) {
	setupOutputLimiterTest(t)
	limiter := New("large-cancel-user", "large-cancel-token", 1, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := limiter.Wait(ctx, 5); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait error=%v, want context deadline exceeded", err)
	}
}

func setupOutputLimiterTest(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousClient, previousEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousClient, previousEnabled
		_ = client.Close()
	})
	return server, client
}

func TestLimiterSharesUserBucketAcrossTokens(t *testing.T) {
	setupOutputLimiterTest(t)
	ctx := context.Background()
	first := New("user-shared", "token-a", 4, 0)
	second := New("user-shared", "token-b", 4, 0)
	if err := first.Wait(ctx, 4); err != nil {
		t.Fatalf("reserve initial burst: %v", err)
	}
	started := time.Now()
	if err := second.Wait(ctx, 1); err != nil {
		t.Fatalf("reserve shared user tokens: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 200*time.Millisecond {
		t.Fatalf("shared user bucket did not delay the second Token: %v", elapsed)
	}
}

func TestLimiterSharesTokenBucketAcrossUsers(t *testing.T) {
	setupOutputLimiterTest(t)
	ctx := context.Background()
	first := New("user-a", "token-shared", 0, 4)
	second := New("user-b", "token-shared", 0, 4)
	if err := first.Wait(ctx, 4); err != nil {
		t.Fatalf("reserve initial burst: %v", err)
	}
	started := time.Now()
	if err := second.Wait(ctx, 1); err != nil {
		t.Fatalf("reserve shared Token tokens: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 200*time.Millisecond {
		t.Fatalf("shared Token bucket did not delay the second user: %v", elapsed)
	}
}

func TestLimiterFallsBackToInstanceLocalBucketWhenRedisFails(t *testing.T) {
	server, _ := setupOutputLimiterTest(t)
	limiter := New("local-user", "local-token", 8, 8)
	if err := limiter.Wait(context.Background(), 8); err != nil {
		t.Fatalf("initial shared burst: %v", err)
	}
	server.Close()
	if err := limiter.Wait(context.Background(), 8); err != nil {
		t.Fatalf("switch to local bucket after Redis failure: %v", err)
	}
	started := time.Now()
	if err := limiter.Wait(context.Background(), 8); err != nil {
		t.Fatalf("local fallback wait: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 700*time.Millisecond {
		t.Fatalf("local fallback did not enforce output speed, elapsed %v", elapsed)
	}
}

func TestLimiterRespectsCancellationBeforeLocalReservation(t *testing.T) {
	limiter := New("cancel-user", "cancel-token", 10, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := limiter.Wait(ctx, 1); err == nil {
		t.Fatal("Wait returned nil for an already cancelled stream")
	}
}

func TestLocalOutputBucketCleanupRunsInBoundedBatches(t *testing.T) {
	now := time.Now()
	localOutputBuckets.Lock()
	previousBuckets := localOutputBuckets.buckets
	previousCleanup := localOutputBuckets.lastCleanup
	localOutputBuckets.buckets = make(map[string]*localOutputBucket, 10002)
	localOutputBuckets.lastCleanup = now.Add(-time.Minute)
	for index := 0; index < 10001; index++ {
		key := fmt.Sprintf("stale:%d", index)
		localOutputBuckets.buckets[key] = &localOutputBucket{tokens: 1, updated: now.Add(-2 * time.Hour), lastUsed: now.Add(-2 * time.Hour)}
	}
	localOutputBuckets.Unlock()
	t.Cleanup(func() {
		localOutputBuckets.Lock()
		localOutputBuckets.buckets = previousBuckets
		localOutputBuckets.lastCleanup = previousCleanup
		localOutputBuckets.Unlock()
	})

	reserveLocalOutputTokens([]localBucketRequest{{key: "active", rate: 1}}, 1, now)
	localOutputBuckets.Lock()
	afterFirstSweep := len(localOutputBuckets.buckets)
	localOutputBuckets.Unlock()
	if afterFirstSweep > 10001-256 {
		t.Fatalf("cleanup removed too few stale buckets in its bounded pass, remaining=%d", afterFirstSweep)
	}

	reserveLocalOutputTokens([]localBucketRequest{{key: "active", rate: 1}}, 1, now.Add(time.Second))
	localOutputBuckets.Lock()
	afterSecondReservation := len(localOutputBuckets.buckets)
	localOutputBuckets.Unlock()
	if afterSecondReservation != afterFirstSweep {
		t.Fatalf("cleanup repeated before its interval, bucket count changed from %d to %d", afterFirstSweep, afterSecondReservation)
	}
}

func TestLocalConcurrencyReservationProtectsFallbackCapacity(t *testing.T) {
	release, allowed := ReserveLocalConcurrency("capacity-user", "capacity-token", 1, 1)
	if !allowed {
		t.Fatal("first local concurrency reservation was denied")
	}
	if _, allowed := ReserveLocalConcurrency("capacity-user", "other-token", 1, 0); allowed {
		t.Fatal("second Token bypassed local user concurrency capacity")
	}
	release()
	releaseAgain, allowed := ReserveLocalConcurrency("capacity-user", "other-token", 1, 0)
	if !allowed {
		t.Fatal("local user concurrency capacity was not released")
	}
	releaseAgain()
}
