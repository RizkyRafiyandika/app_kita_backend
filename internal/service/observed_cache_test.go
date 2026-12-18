package service_test

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"context"
	"sync"
	"testing"
	"time"
)

// memStore adalah implementasi cache.Store in-memory sederhana untuk test unit service tanpa Redis.
type memStore struct {
	mu   sync.Mutex
	data map[string][]byte
	vers map[string]int
}

func newMemStore() *memStore {
	return &memStore{data: map[string][]byte{}, vers: map[string]int{}}
}
func (m *memStore) Get(_ context.Context, k string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[k]
	return v, ok
}
func (m *memStore) Set(_ context.Context, k string, v []byte, _ time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[k] = append([]byte(nil), v...)
}
func (m *memStore) Del(_ context.Context, keys ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.data, k)
	}
}
func (m *memStore) Version(_ context.Context, nk string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return string(rune('0' + m.vers[nk]))
}
func (m *memStore) BumpVersion(_ context.Context, nks ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, nk := range nks {
		m.vers[nk]++
	}
}
func (m *memStore) Stats() cache.Stats { return cache.Stats{} }

type stubObserved struct {
	overviewCalls int
	historyCalls  int
}

func (s *stubObserved) List(context.Context, string) ([]model.ObservedPatientView, error) {
	return nil, nil
}
func (s *stubObserved) Today(context.Context, string, string, string) (*service.ObservedToday, error) {
	return &service.ObservedToday{}, nil
}
func (s *stubObserved) History(_ context.Context, _, patientID string, _ int) (*service.ObservedHistory, error) {
	s.historyCalls++
	return &service.ObservedHistory{PatientID: patientID, StreakDays: s.historyCalls}, nil
}
func (s *stubObserved) Overview(_ context.Context, _ string) (*service.FamilyOverview, error) {
	s.overviewCalls++
	return &service.FamilyOverview{
		Summary: service.FamilyOverviewSummary{WatchingCount: s.overviewCalls},
	}, nil
}
func (s *stubObserved) MarkAlertsRead(context.Context, string) (time.Time, error) {
	return time.Now().UTC(), nil
}
func (s *stubObserved) SetOfflineMute(_ context.Context, _, _ string, muted bool) (bool, error) {
	return muted, nil
}

func TestCachedObservedService_CacheAsideAndInvalidation(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	cache.RegisterHooks(store, nil)
	t.Cleanup(func() { cache.RegisterHooks(nil, nil) })

	base := &stubObserved{}
	svc := service.NewCachedObservedService(base, store)

	// Overview: panggilan 1 miss -> DB; panggilan 2 hit cache.
	ov1, err := svc.Overview(ctx, "obs-1")
	if err != nil || ov1.Summary.WatchingCount != 1 {
		t.Fatalf("overview 1 salah: %+v err=%v", ov1, err)
	}
	ov2, err := svc.Overview(ctx, "obs-1")
	if err != nil || ov2.Summary.WatchingCount != 1 || base.overviewCalls != 1 {
		t.Fatalf("overview 2 harus dari cache (calls=1), aktual=%d", base.overviewCalls)
	}

	// MarkAlertsRead -> langsung menginvalidasi overview user tersebut.
	if _, err := svc.MarkAlertsRead(ctx, "obs-1"); err != nil {
		t.Fatalf("MarkAlertsRead: %v", err)
	}
	ov3, err := svc.Overview(ctx, "obs-1")
	if err != nil || ov3.Summary.WatchingCount != 2 || base.overviewCalls != 2 {
		t.Fatalf("overview 3 harus baca ulang DB sesudah MarkAlertsRead, calls=%d", base.overviewCalls)
	}

	// History: panggilan 1 miss, panggilan 2 hit, lalu patient sync menginvalidasi keduanya.
	if _, err := svc.History(ctx, "obs-1", "pat-1", 7); err != nil {
		t.Fatalf("history 1: %v", err)
	}
	if _, err := svc.History(ctx, "obs-1", "pat-1", 7); err != nil {
		t.Fatalf("history 2: %v", err)
	}
	if base.historyCalls != 1 {
		t.Fatalf("history 2 harus hit cache (calls=1), aktual=%d", base.historyCalls)
	}

	cache.InvalidateFamilyPatient(ctx, "pat-1", "obs-1")

	h3, err := svc.History(ctx, "obs-1", "pat-1", 7)
	if err != nil || h3.StreakDays != 2 || base.historyCalls != 2 {
		t.Fatalf("history 3 harus baca ulang DB sesudah patient sync, calls=%d", base.historyCalls)
	}
	if _, err := svc.Overview(ctx, "obs-1"); err != nil || base.overviewCalls != 3 {
		t.Fatalf("overview obs-1 harus ikut terinvalidasi sesudah patient sync, calls=%d", base.overviewCalls)
	}
}

type slowStubObserved struct {
	stubObserved
	mu    sync.Mutex
	calls int
	delay time.Duration
}

func (s *slowStubObserved) Overview(_ context.Context, _ string) (*service.FamilyOverview, error) {
	time.Sleep(s.delay)
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()
	return &service.FamilyOverview{
		Summary: service.FamilyOverviewSummary{WatchingCount: n},
	}, nil
}

func TestCachedObservedService_SingleflightCoalescesConcurrentMisses(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	cache.RegisterHooks(store, nil)
	t.Cleanup(func() { cache.RegisterHooks(nil, nil) })

	base := &slowStubObserved{delay: 40 * time.Millisecond}
	svc := service.NewCachedObservedService(base, store)

	const goroutines = 8
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	counts := make(chan int, goroutines)

	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ov, err := svc.Overview(ctx, "obs-concurrent")
			if err != nil {
				errs <- err
				return
			}
			counts <- ov.Summary.WatchingCount
		}()
	}
	wg.Wait()
	close(errs)
	close(counts)

	for err := range errs {
		t.Fatalf("unexpected error: %v", err)
	}
	if base.calls != 1 {
		t.Fatalf("singleflight harus menggabungkan 8 miss bersamaan jadi 1 call DB, aktual=%d", base.calls)
	}
	for c := range counts {
		if c != 1 {
			t.Fatalf("semua caller harus mendapat hasil yang sama (1), aktual=%d", c)
		}
	}
}
