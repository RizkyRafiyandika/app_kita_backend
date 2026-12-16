package cache

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// Stats mencatat performa cache di memori (thread-safe) untuk observability & Fase 2 /metrics.
type Stats struct {
	Hits          int64 `json:"hits"`
	Misses        int64 `json:"misses"`
	Invalidations int64 `json:"invalidations"`
	Errors        int64 `json:"errors"`
}

// Store adalah antarmuka cache kunci-nilai dengan dukungan versioned namespace (O(1) invalidation
// tanpa KEYS/SCAN yang memblokir Redis di production).
type Store interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration)
	Del(ctx context.Context, keys ...string)
	// Version membaca angka versi namespace saat ini ("0" bila belum pernah di-bump).
	Version(ctx context.Context, namespaceKey string) string
	// BumpVersion menaikkan versi namespace secara atomik (INCR) sehingga semua key lama otomatis basi.
	BumpVersion(ctx context.Context, namespaceKeys ...string)
	Stats() Stats
}

// NoopStore dipakai saat REDIS_HOST kosong: semua operasi aman tanpa efek samping.
type NoopStore struct{}

func (NoopStore) Get(context.Context, string) ([]byte, bool)       { return nil, false }
func (NoopStore) Set(context.Context, string, []byte, time.Duration) {}
func (NoopStore) Del(context.Context, ...string)                   {}
func (NoopStore) Version(context.Context, string) string           { return "0" }
func (NoopStore) BumpVersion(context.Context, ...string)           {}
func (NoopStore) Stats() Stats                                     { return Stats{} }

// RedisStore membungkus *redis.Client dengan prinsip fail-open: gangguan Redis sementara hanya
// dicatat di log dan dilompati ke Postgres, tidak pernah membuat API membalas 500.
type RedisStore struct {
	rdb           *redis.Client
	prefix        string
	hits          atomic.Int64
	misses        atomic.Int64
	invalidations atomic.Int64
	errs          atomic.Int64
}

// NewRedisStore membuat store cache berbasis Redis. Jika rdb == nil, otomatis mengembalikan NoopStore.
func NewRedisStore(rdb *redis.Client, prefix string) Store {
	if rdb == nil {
		return NoopStore{}
	}
	return &RedisStore{rdb: rdb, prefix: prefix}
}

func (s *RedisStore) key(k string) string {
	if s.prefix == "" {
		return k
	}
	return s.prefix + ":" + k
}

func (s *RedisStore) Get(ctx context.Context, key string) ([]byte, bool) {
	b, err := s.rdb.Get(ctx, s.key(key)).Bytes()
	if err == nil {
		s.hits.Add(1)
		return b, true
	}
	if errors.Is(err, redis.Nil) {
		s.misses.Add(1)
		return nil, false
	}
	s.errs.Add(1)
	slog.Warn("cache: get gagal (fail-open ke DB)", "key", key, "err", err)
	return nil, false
}

func (s *RedisStore) Set(ctx context.Context, key string, val []byte, ttl time.Duration) {
	if err := s.rdb.Set(ctx, s.key(key), val, ttl).Err(); err != nil {
		s.errs.Add(1)
		slog.Warn("cache: set gagal", "key", key, "err", err)
	}
}

func (s *RedisStore) Del(ctx context.Context, keys ...string) {
	if len(keys) == 0 {
		return
	}
	full := make([]string, len(keys))
	for i, k := range keys {
		full[i] = s.key(k)
	}
	if err := s.rdb.Del(ctx, full...).Err(); err != nil {
		s.errs.Add(1)
		slog.Warn("cache: del gagal", "keys", keys, "err", err)
		return
	}
	s.invalidations.Add(int64(len(keys)))
}

func (s *RedisStore) Version(ctx context.Context, namespaceKey string) string {
	v, err := s.rdb.Get(ctx, s.key(namespaceKey)).Int64()
	if err == nil {
		return strconv.FormatInt(v, 10)
	}
	if !errors.Is(err, redis.Nil) {
		s.errs.Add(1)
		slog.Warn("cache: baca versi gagal", "namespace", namespaceKey, "err", err)
	}
	return "0"
}

func (s *RedisStore) BumpVersion(ctx context.Context, namespaceKeys ...string) {
	if len(namespaceKeys) == 0 {
		return
	}
	pipe := s.rdb.Pipeline()
	for _, nk := range namespaceKeys {
		k := s.key(nk)
		pipe.Incr(ctx, k)
		// Versi disimpan 24 jam agar tidak menumpuk selamanya, jauh lebih lama dari TTL data cache.
		pipe.Expire(ctx, k, 24*time.Hour)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		s.errs.Add(1)
		slog.Warn("cache: bump versi gagal", "namespaces", namespaceKeys, "err", err)
		return
	}
	s.invalidations.Add(int64(len(namespaceKeys)))
}

func (s *RedisStore) Stats() Stats {
	return Stats{
		Hits:          s.hits.Load(),
		Misses:        s.misses.Load(),
		Invalidations: s.invalidations.Load(),
		Errors:        s.errs.Load(),
	}
}
