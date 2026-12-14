package common

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common/logger"
)

var RDB redis.Cmdable
var RedisEnabled bool

func ensureRedisClient() error {
	if !RedisEnabled {
		return errors.New("redis is disabled")
	}
	if RDB == nil {
		return errors.New("redis client is not initialized")
	}
	return nil
}

// InitRedisClient publishes the shared client only after Redis accepts a PING.
func InitRedisClient() error {
	if RedisConnString == "" {
		return errors.New("redis.conn_string is required")
	}
	var client redis.UniversalClient
	if RedisMasterName == "" {
		opt, err := redis.ParseURL(RedisConnString)
		if err != nil {
			// URL parsing errors may contain the original credentials.
			return errors.New("invalid redis.conn_string")
		}
		client = redis.NewClient(opt)
	} else {
		addrs := strings.Split(RedisConnString, ",")
		for i, addr := range addrs {
			addrs[i] = strings.TrimSpace(addr)
			host, port, err := net.SplitHostPort(addrs[i])
			if err != nil || host == "" || port == "" {
				return errors.New("redis.conn_string must contain comma-separated host:port addresses in Sentinel mode")
			}
		}
		client = redis.NewFailoverClient(&redis.FailoverOptions{
			SentinelAddrs:    addrs,
			Password:         RedisPassword,
			SentinelPassword: RedisSentinelPassword,
			MasterName:       RedisMasterName,
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return fmt.Errorf("Redis ping failed: %w", err)
	}
	RDB = client
	RedisEnabled = true
	logger.SysLog("Redis dependency initialized")
	return nil
}

func RedisSet(key string, value string, expiration time.Duration) error {
	if err := ensureRedisClient(); err != nil {
		return err
	}
	ctx := context.Background()
	return RDB.Set(ctx, key, value, expiration).Err()
}

func RedisGet(key string) (string, error) {
	if err := ensureRedisClient(); err != nil {
		return "", err
	}
	ctx := context.Background()
	return RDB.Get(ctx, key).Result()
}

func RedisDel(key string) error {
	if err := ensureRedisClient(); err != nil {
		return err
	}
	ctx := context.Background()
	return RDB.Del(ctx, key).Err()
}

func RedisDelByPattern(pattern string) error {
	if err := ensureRedisClient(); err != nil {
		return err
	}
	ctx := context.Background()
	var cursor uint64
	for {
		keys, nextCursor, err := RDB.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if err := RDB.Del(ctx, keys...).Err(); err != nil {
				return err
			}
		}
		cursor = nextCursor
		if cursor == 0 {
			return nil
		}
	}
}

func RedisDecrease(key string, value int64) error {
	if err := ensureRedisClient(); err != nil {
		return err
	}
	ctx := context.Background()
	return RDB.DecrBy(ctx, key, value).Err()
}
