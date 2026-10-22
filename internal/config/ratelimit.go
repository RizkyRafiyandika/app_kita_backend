package config

import (
	"app-kita/internal/ratelimit"
	"context"
	"log"
	"log/slog"
	"strconv"

	"github.com/redis/go-redis/v9"
)

func LoadRateLimiter(ctx context.Context) ratelimit.Limiter {
	host := getEnv("REDIS_HOST", "")
	if host == "" {
		slog.Info("rate limit: REDIS_HOST kosong, pakai token bucket memori (cukup untuk 1 instance)")
		mem := ratelimit.NewMemory()
		mem.StartGC(ctx, 0, 0) // 0,0 -> default: pangkas tiap 10 menit, buang entri menganggur >30 menit
		return mem
	}

	port, err := strconv.Atoi(getEnv("REDIS_PORT", "6379"))
	if err != nil {
		log.Fatalf("rate limit: REDIS_PORT bukan angka: %v", err)
	}
	db, err := strconv.Atoi(getEnv("REDIS_DB", "0"))
	if err != nil {
		log.Fatalf("rate limit: REDIS_DB bukan angka: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:     host + ":" + strconv.Itoa(port),
		Username: getEnv("REDIS_USERNAME", ""),
		Password: getEnv("REDIS_PASSWORD", ""),
		DB:       db,
	})

	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Fatalf("rate limit: gagal konek Redis di %s:%d: %v", host, port, err)
	}

	slog.Info("rate limit: pakai token bucket Redis", "host", host, "port", port, "db", db)
	return ratelimit.NewRedis(rdb)
}
