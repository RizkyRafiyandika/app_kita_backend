package ratelimit

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

type redisLimiter struct {
	rdb          *redis.Client
	script       *redis.Script
	refundScript *redis.Script
	now          func() time.Time
}

func NewRedis(rdb *redis.Client) *redisLimiter {
	return &redisLimiter{
		rdb:          rdb,
		script:       redis.NewScript(tokenBucketLua),
		refundScript: redis.NewScript(refundLua),
		now:          time.Now,
	}
}

const tokenBucketLua = `
local key      = KEYS[1]
local capacity = tonumber(ARGV[1])
local refill   = tonumber(ARGV[2])
local now_ms   = tonumber(ARGV[3])
local cost     = tonumber(ARGV[4])

-- Baca state terakhir. Kalau belum ada, mulai dengan ember PENUH.
local data   = redis.call('HMGET', key, 'tokens', 'ts')
local tokens = tonumber(data[1])
local ts     = tonumber(data[2])
if tokens == nil then
  tokens = capacity
  ts     = now_ms
end

-- Refill lazy: alih-alih punya timer, kita hitung berapa token yang "seharusnya" sudah terisi
-- sejak terakhir dilihat, berdasarkan waktu yang berlalu. Ini kunci token bucket tanpa job
-- latar belakang.
local elapsed = math.max(0, now_ms - ts) / 1000.0
tokens = math.min(capacity, tokens + elapsed * refill)

local allowed = 0
local retry_after_ms = 0
if tokens >= cost then
  allowed = 1
  tokens  = tokens - cost
else
  -- Berapa lama lagi sampai token cukup untuk 1 request? (cost - tokens) / refill detik.
  if refill > 0 then
    retry_after_ms = math.ceil(((cost - tokens) / refill) * 1000)
  else
    retry_after_ms = -1
  end
end

-- Simpan state baru. TTL = waktu untuk mengisi ember dari kosong sampai penuh, plus marjin.
-- Setelah selama itu menganggur, ember pasti penuh lagi sehingga aman dilupakan Redis.
redis.call('HSET', key, 'tokens', tokens, 'ts', now_ms)
if refill > 0 then
  local ttl_ms = math.ceil((capacity / refill) * 1000) + 1000
  redis.call('PEXPIRE', key, ttl_ms)
end

return { allowed, math.floor(tokens), retry_after_ms }
`

const refundLua = `
local key      = KEYS[1]
local capacity = tonumber(ARGV[1])
local refill   = tonumber(ARGV[2])
local now_ms   = tonumber(ARGV[3])

local data = redis.call('HMGET', key, 'tokens', 'ts')
local tokens = tonumber(data[1])
local ts     = tonumber(data[2])
if tokens == nil then
  return 0
end

local elapsed = math.max(0, now_ms - ts) / 1000.0
tokens = math.min(capacity, tokens + elapsed * refill + 1)

redis.call('HSET', key, 'tokens', tokens, 'ts', now_ms)
if refill > 0 then
  local ttl_ms = math.ceil((capacity / refill) * 1000) + 1000
  redis.call('PEXPIRE', key, ttl_ms)
end
return 1
`

func (r *redisLimiter) Allow(ctx context.Context, key string, rule Rule) (Decision, error) {
	now := r.now()
	redisKey := "rl:" + key

	res, err := r.script.Run(ctx, r.rdb,
		[]string{redisKey},
		rule.Capacity,
		rule.RefillPerSecond,
		now.UnixMilli(),
		1, // cost
	).Result()
	if err != nil {
		return Decision{}, fmt.Errorf("ratelimit redis: %w", err)
	}

	vals, ok := res.([]interface{})
	if !ok || len(vals) != 3 {
		return Decision{}, fmt.Errorf("ratelimit redis: bentuk balasan tak terduga: %v", res)
	}

	allowed, _ := vals[0].(int64)
	remaining, _ := vals[1].(int64)
	retryAfterMs, _ := vals[2].(int64)

	d := Decision{
		Allowed:   allowed == 1,
		Remaining: int(remaining),
	}
	if !d.Allowed && retryAfterMs > 0 {
		d.RetryAfter = time.Duration(retryAfterMs) * time.Millisecond
	}
	return d, nil
}

func (r *redisLimiter) Refund(ctx context.Context, key string, rule Rule) {
	now := r.now()
	err := r.refundScript.Run(ctx, r.rdb,
		[]string{"rl:" + key},
		rule.Capacity,
		rule.RefillPerSecond,
		now.UnixMilli(),
	).Err()
	if err != nil {

		slog.Warn("ratelimit redis: refund gagal", "key", key, "err", err)
	}
}
