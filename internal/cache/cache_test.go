package cache_test

import (
	"app-kita/internal/cache"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func openTestRedis(t *testing.T) (*redis.Client, string) {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379", DB: 15})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("Redis lokal tidak aktif di localhost:6379: %v", err)
	}
	prefix := "test:" + uuid.NewString()
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer ccancel()
		var cursor uint64
		for {
			keys, next, err := rdb.Scan(cctx, cursor, prefix+":*", 100).Result()
			if err != nil {
				break
			}
			if len(keys) > 0 {
				_ = rdb.Del(cctx, keys...).Err()
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
		_ = rdb.Close()
	})
	return rdb, prefix
}

func TestRedisStore_GetSetAndVersionInvalidation(t *testing.T) {
	rdb, prefix := openTestRedis(t)
	ctx := context.Background()
	st := cache.NewRedisStore(rdb, prefix)

	if _, ok := st.Get(ctx, "k1"); ok {
		t.Fatal("key baru tidak boleh hit")
	}
	st.Set(ctx, "k1", []byte("halo"), 10*time.Second)
	got, ok := st.Get(ctx, "k1")
	if !ok || string(got) != "halo" {
		t.Fatalf("mau hit 'halo', dapat ok=%v val=%q", ok, string(got))
	}

	v0 := st.Version(ctx, "v:pat:p1")
	st.BumpVersion(ctx, "v:pat:p1")
	v1 := st.Version(ctx, "v:pat:p1")
	if v0 == v1 {
		t.Fatalf("versi harus berubah sesudah BumpVersion: v0=%s v1=%s", v0, v1)
	}

	stats := st.Stats()
	if stats.Hits != 1 || stats.Misses != 1 || stats.Invalidations != 1 {
		t.Fatalf("statistik cache tak sesuai: %+v", stats)
	}
}

type stubVerifier struct {
	calls atomic.Int32
	err   atomic.Value // menyimpan error wrapper
}

type errBox struct{ err error }

func (s *stubVerifier) setErr(err error) { s.err.Store(errBox{err: err}) }

func (s *stubVerifier) CheckSession(_ context.Context, _ string) error {
	s.calls.Add(1)
	if v := s.err.Load(); v != nil {
		return v.(errBox).err
	}
	return nil
}

func TestSessionCache_CachesActiveAndInvalidatesImmediately(t *testing.T) {
	rdb, prefix := openTestRedis(t)
	ctx := context.Background()
	st := cache.NewRedisStore(rdb, prefix)

	stub := &stubVerifier{}
	sc := cache.NewSessionCache(stub, st, 30*time.Second)

	// Panggilan 1: miss -> query DB (calls=1) -> simpan di Redis.
	if err := sc.CheckUserSession(ctx, "u1", "s1"); err != nil {
		t.Fatalf("panggilan 1 harus sukses: %v", err)
	}
	// Panggilan 2: hit Redis -> tidak menyentuh DB (calls tetap 1).
	if err := sc.CheckUserSession(ctx, "u1", "s1"); err != nil {
		t.Fatalf("panggilan 2 harus sukses dari cache: %v", err)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("DB seharusnya hanya dipanggil 1x, aktual=%d", stub.calls.Load())
	}

	// Logout / pindah HP -> cabut sesi & invalidasi O(1).
	errRevoked := errors.New("session_revoked")
	stub.setErr(errRevoked)
	sc.InvalidateUser(ctx, "u1")

	// Panggilan 3: langsung gagal tanpa menunggu TTL 30 detik habis.
	if err := sc.CheckUserSession(ctx, "u1", "s1"); !errors.Is(err, errRevoked) {
		t.Fatalf("setelah invalidasi harus langsung ditolak, dapat %v", err)
	}
	if stub.calls.Load() != 2 {
		t.Fatalf("DB seharusnya dipanggil ke-2 kali sesudah invalidasi, aktual=%d", stub.calls.Load())
	}
}

func TestRedisLocker_MutualExclusionAndSafeLuaUnlock(t *testing.T) {
	rdb, prefix := openTestRedis(t)
	ctx := context.Background()
	locker := cache.NewRedisLocker(rdb, prefix)

	releaseA, okA, err := locker.Acquire(ctx, "lock:sweeper", 150*time.Millisecond)
	if err != nil || !okA {
		t.Fatalf("instance A harus dapat lock: ok=%v err=%v", okA, err)
	}

	// Instance B mencoba mengambil lock yang sama -> harus ditolak.
	_, okB, err := locker.Acquire(ctx, "lock:sweeper", 5*time.Second)
	if err != nil || okB {
		t.Fatalf("instance B tidak boleh dapat lock saat A masih memegang: ok=%v err=%v", okB, err)
	}

	// Simulasikan lock A kedaluwarsa, lalu B mengambil lock baru.
	time.Sleep(200 * time.Millisecond)
	releaseB, okB2, err := locker.Acquire(ctx, "lock:sweeper", 5*time.Second)
	if err != nil || !okB2 {
		t.Fatalf("instance B harus dapat lock setelah A kedaluwarsa: ok=%v err=%v", okB2, err)
	}
	defer releaseB(ctx)

	// A terlambat melepas lock lamanya -> skrip Lua TIDAK boleh menghapus lock milik B!
	releaseA(ctx)

	_, okC, err := locker.Acquire(ctx, "lock:sweeper", 5*time.Second)
	if err != nil || okC {
		t.Fatalf("lock milik B tidak boleh terhapus oleh releaseA yang basi: ok=%v err=%v", okC, err)
	}
}

func TestOutboxBroadcaster_PubSubWake(t *testing.T) {
	rdb, _ := openTestRedis(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	woken := make(chan struct{}, 4)
	sub := cache.NewOutboxBroadcaster(rdb, func() {
		select {
		case woken <- struct{}{}:
		default:
		}
	})
	go sub.Subscribe(ctx)

	// Beri waktu singkat agar subscription aktif di Redis sebelum publish.
	time.Sleep(50 * time.Millisecond)

	pub := cache.NewOutboxBroadcaster(rdb, nil)
	pub.Wake()

	select {
	case <-woken:
	case <-time.After(2 * time.Second):
		t.Fatal("subscriber tidak menerima sinyal wake dari Redis Pub/Sub")
	}
}
