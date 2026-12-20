package model

import (
	"errors"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
)

func TestCacheIsUserEnabledRetainsAuthoritativeResultWhenRedisFails(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(map[bool]string{true: "enabled", false: "disabled"}[enabled], func(t *testing.T) {
			server := miniredis.RunT(t)
			server.SetError("ERR injected cache failure")
			client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			previousClient, previousEnabled, previousRepository := common.RDB, common.RedisEnabled, userRepo
			common.RDB, common.RedisEnabled = client, true
			userRepo = UserRepository{
				GetUserById: func(string, bool) (*User, error) { return nil, nil },
				IsUserEnabled: func(id string) (bool, error) {
					if id != "cache-status-user" {
						t.Fatalf("unexpected user %q", id)
					}
					return enabled, nil
				},
			}
			t.Cleanup(func() {
				common.RDB, common.RedisEnabled, userRepo = previousClient, previousEnabled, previousRepository
				_ = client.Close()
			})
			got, err := CacheIsUserEnabled("cache-status-user")
			if err != nil || got != enabled {
				t.Fatalf("CacheIsUserEnabled() = %v, %v, want authoritative status %v, nil", got, err, enabled)
			}
		})
	}
}

func TestCacheIsUserEnabledPreservesAuthoritativeReadFailure(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousClient, previousEnabled, previousRepository := common.RDB, common.RedisEnabled, userRepo
	common.RDB, common.RedisEnabled = client, true
	want := errors.New("injected authoritative database failure")
	userRepo = UserRepository{
		GetUserById:   func(string, bool) (*User, error) { return nil, nil },
		IsUserEnabled: func(string) (bool, error) { return false, want },
	}
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled, userRepo = previousClient, previousEnabled, previousRepository
		_ = client.Close()
	})
	if enabled, err := CacheIsUserEnabled("cache-status-user"); enabled || !errors.Is(err, want) {
		t.Fatalf("CacheIsUserEnabled() = %v, %v, want false and the database failure", enabled, err)
	}
}
