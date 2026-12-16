package config

import (
	"app-kita/internal/ratelimit"
	"context"
	"log/slog"

	"github.com/redis/go-redis/v9"
)

// LoadRateLimiter membangun token-bucket rate limiter. Jika rdb tersedia, memakai Redis
// bersama (aman untuk multi-instance); jika nil, jatuh ke memori lokal proses.
func LoadRateLimiter(ctx context.Context, rdb *redis.Client) ratelimit.Limiter {
	if rdb == nil {
		slog.Info("rate limit: pakai token bucket memori (cukup untuk 1 instance)")
		mem := ratelimit.NewMemory()
		mem.StartGC(ctx, 0, 0) // 0,0 -> default: pangkas tiap 10 menit, buang entri menganggur >30 menit
		return mem
	}
	slog.Info("rate limit: pakai token bucket Redis")
	return ratelimit.NewRedis(rdb)
}
