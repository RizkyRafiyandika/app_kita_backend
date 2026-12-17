package cache_test

import (
	"app-kita/internal/cache"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memCacheStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemCacheStore() *memCacheStore {
	return &memCacheStore{data: make(map[string][]byte)}
}

func (m *memCacheStore) Get(_ context.Context, key string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	return v, ok
}

func (m *memCacheStore) Set(_ context.Context, key string, val []byte, _ time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = val
}

func (m *memCacheStore) Del(_ context.Context, keys ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.data, k)
	}
}

func (m *memCacheStore) Version(context.Context, string) string { return "1" }
func (m *memCacheStore) BumpVersion(context.Context, ...string)  {}
func (m *memCacheStore) Stats() cache.Stats                      { return cache.Stats{} }

type samplePayload struct {
	Name string `json:"name"`
}

func TestFlight_FetchJSONCoalescesConcurrentMissesAndCaches(t *testing.T) {
	store := newMemCacheStore()
	flight := cache.NewFlight(store, 2*time.Second)

	var calls atomic.Int32
	const workers = 10
	var wg sync.WaitGroup
	wg.Add(workers)

	results := make([]*samplePayload, workers)
	errs := make([]error, workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = cache.FetchJSON(
				context.Background(),
				flight,
				"sample:k1",
				time.Minute,
				"sample",
				func(context.Context) (*samplePayload, error) {
					calls.Add(1)
					time.Sleep(30 * time.Millisecond)
					return &samplePayload{Name: "shared"}, nil
				},
			)
		}(i)
	}
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("expected 1 loader call, got %d", calls.Load())
	}
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if results[i] == nil || results[i].Name != "shared" {
			t.Fatalf("worker %d unexpected payload: %+v", i, results[i])
		}
	}

	// Panggilan berikutnya harus membaca dari cache tanpa memanggil loader.
	cached, err := cache.FetchJSON(
		context.Background(),
		flight,
		"sample:k1",
		time.Minute,
		"sample",
		func(context.Context) (*samplePayload, error) {
			calls.Add(1)
			return &samplePayload{Name: "fresh"}, nil
		},
	)
	if err != nil || cached.Name != "shared" || calls.Load() != 1 {
		t.Fatalf("expected cache hit without loader call, got cached=%+v err=%v calls=%d", cached, err, calls.Load())
	}
}

func TestFlight_FetchJSONIsolatesCallerCancellation(t *testing.T) {
	store := newMemCacheStore()
	flight := cache.NewFlight(store, 2*time.Second)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	started := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(2)

	var leaderErr, followerErr error
	var followerRes *samplePayload

	go func() {
		defer wg.Done()
		_, leaderErr = cache.FetchJSON(leaderCtx, flight, "sample:cancel", time.Minute, "sample", func(ctx context.Context) (*samplePayload, error) {
			close(started)
			<-time.After(40 * time.Millisecond)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return &samplePayload{Name: "survived"}, nil
		})
	}()

	<-started
	go func() {
		defer wg.Done()
		followerRes, followerErr = cache.FetchJSON(context.Background(), flight, "sample:cancel", time.Minute, "sample", func(context.Context) (*samplePayload, error) {
			return nil, errors.New("should not run second loader")
		})
	}()

	cancelLeader()
	wg.Wait()

	if leaderErr != nil {
		t.Fatalf("leader shared singleflight should still succeed via WithoutCancel, got %v", leaderErr)
	}
	if followerErr != nil || followerRes == nil || followerRes.Name != "survived" {
		t.Fatalf("follower expected 'survived', got res=%+v err=%v", followerRes, followerErr)
	}
}

func TestFlight_FetchJSONDifferentKeysAndNilFallback(t *testing.T) {
	store := newMemCacheStore()
	flight := cache.NewFlight(store, 2*time.Second)

	var calls atomic.Int32
	_, errA := cache.FetchJSON(context.Background(), flight, "k:a", time.Minute, "a", func(context.Context) (samplePayload, error) {
		calls.Add(1)
		return samplePayload{Name: "A"}, nil
	})
	_, errB := cache.FetchJSON(context.Background(), flight, "k:b", time.Minute, "b", func(context.Context) (samplePayload, error) {
		calls.Add(1)
		return samplePayload{Name: "B"}, nil
	})
	direct, errNil := cache.FetchJSON(context.Background(), nil, "k:nil", time.Minute, "nil", func(context.Context) (samplePayload, error) {
		calls.Add(1)
		return samplePayload{Name: "nil"}, nil
	})
	if errA != nil || errB != nil || errNil != nil || direct.Name != "nil" || calls.Load() != 3 {
		t.Fatalf("unexpected behavior: errA=%v errB=%v errNil=%v direct=%+v calls=%d", errA, errB, errNil, direct, calls.Load())
	}
}
