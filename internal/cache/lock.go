package cache

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// Locker menyediakan distributed lock untuk mencegah background scheduler (Sweeper, Janitor)
// berjalan ganda saat API dijalankan lebih dari 1 instance.
type Locker interface {
	// Acquire mencoba mengambil kunci dengan masa berlaku ttl. Jika acquired == true, pemanggil
	// wajib memanggil release(ctx) sesudah pekerjaan selesai.
	Acquire(ctx context.Context, key string, ttl time.Duration) (release func(context.Context), acquired bool, err error)
}

// NoopLocker dipakai pada mode 1-instance tanpa Redis: kunci selalu langsung didapat.
type NoopLocker struct{}

func (NoopLocker) Acquire(context.Context, string, time.Duration) (func(context.Context), bool, error) {
	return func(context.Context) {}, true, nil
}

// unlockLua memastikan hanya pemegang token yang sah yang boleh menghapus kunci (compare-and-delete
// atomik). Jika lock sudah kedaluwarsa dan diambil instance lain, unlock tidak akan salah menghapus.
var unlockLua = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

type RedisLocker struct {
	rdb    *redis.Client
	prefix string
}

// NewRedisLocker membuat distributed lock berbasis Redis SET NX EX + Lua unlock.
// Jika rdb == nil, otomatis mengembalikan NoopLocker.
func NewRedisLocker(rdb *redis.Client, prefix string) Locker {
	if rdb == nil {
		return NoopLocker{}
	}
	return &RedisLocker{rdb: rdb, prefix: prefix}
}

func (l *RedisLocker) Acquire(ctx context.Context, key string, ttl time.Duration) (func(context.Context), bool, error) {
	fullKey := key
	if l.prefix != "" {
		fullKey = l.prefix + ":" + key
	}
	token := randomToken()
	ok, err := l.rdb.SetNX(ctx, fullKey, token, ttl).Result()
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	release := func(rctx context.Context) {
		unlockCtx, cancel := context.WithTimeout(rctx, 2*time.Second)
		defer cancel()
		if err := unlockLua.Run(unlockCtx, l.rdb, []string{fullKey}, token).Err(); err != nil && err != redis.Nil {
			slog.Warn("lock: gagal melepas kunci Redis", "key", fullKey, "err", err)
		}
	}
	return release, true, nil
}

func randomToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
