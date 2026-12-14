package common

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/random"
)

var ErrWalletNonceExpired = errors.New("nonce 无效或已过期")

func walletNonceKey(address string) string {
	return "wallet_challenge:" + strings.ToLower(address)
}

func GenerateWalletNonce(ctx context.Context, address, prefix, chainID string) (nonce, message string, expires time.Time, err error) {
	if err = ensureRedisClient(); err != nil {
		return
	}
	ttl := time.Duration(config.NonceTTLMinutes) * time.Minute
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	now := time.Now().UTC()
	nonce = random.GetUUID()
	message = prefix + "\nNonce: " + nonce + "\nAddress: " + address + "\nIssued At: " + now.Format(time.RFC3339)
	if chainID != "" {
		message += "\nChainId: " + chainID
	}
	err = RDB.Set(ctx, walletNonceKey(address), nonce+"\n"+message, ttl).Err()
	return nonce, message, now.Add(ttl), err
}

func GetWalletNonce(ctx context.Context, address string) (nonce, message string, err error) {
	if err = ensureRedisClient(); err != nil {
		return
	}
	raw, err := RDB.Get(ctx, walletNonceKey(address)).Result()
	if errors.Is(err, redis.Nil) {
		return "", "", ErrWalletNonceExpired
	}
	if err != nil {
		return "", "", err
	}
	nonce, message, ok := strings.Cut(raw, "\n")
	if !ok {
		return "", "", ErrWalletNonceExpired
	}
	return nonce, message, nil
}

var consumeWalletNonce = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0`)

func ConsumeWalletNonce(ctx context.Context, address, nonce, message string) error {
	if err := ensureRedisClient(); err != nil {
		return err
	}
	n, err := consumeWalletNonce.Run(ctx, RDB, []string{walletNonceKey(address)}, nonce+"\n"+message).Int()
	if err == nil && n == 0 {
		return ErrWalletNonceExpired
	}
	return err
}
