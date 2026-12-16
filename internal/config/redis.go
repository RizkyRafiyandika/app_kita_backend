package config

import (
	"context"
	"log"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

func ConnectRedis(ctx context.Context) *redis.Client {
	host := getEnv("REDIS_HOST", "")
	if host == "" {
		slog.Info("redis: REDIS_HOST kosong, berjalan tanpa Redis (mode 1 instance)")
		return nil
	}

	port, err := strconv.Atoi(getEnv("REDIS_PORT", "6379"))
	if err != nil {
		log.Fatalf("redis: REDIS_PORT bukan angka: %v", err)
	}
	db, err := strconv.Atoi(getEnv("REDIS_DB", "0"))
	if err != nil {
		log.Fatalf("redis: REDIS_DB bukan angka: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:         host + ":" + strconv.Itoa(port),
		Username:     getEnv("REDIS_USERNAME", ""),
		Password:     getEnv("REDIS_PASSWORD", ""),
		DB:           db,
		DialTimeout:  3 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})

	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		log.Fatalf("redis: gagal konek ke %s:%d: %v", host, port, err)
	}

	slog.Info("redis: terhubung", "host", host, "port", port, "db", db)
	return rdb
}
