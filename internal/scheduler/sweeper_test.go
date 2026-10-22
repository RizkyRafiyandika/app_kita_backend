package scheduler_test

import (
	"app-kita/internal/model"
	"app-kita/internal/scheduler"
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// fakeOccurrenceRepo cuma implementasi minimal buat test Sweeper -- yang dicek di sini CARA
// Sweeper memanggil repo (jam berapa yang dikirim), bukan query SQL-nya (itu sudah ditest
// langsung ke Postgres di internal/repository/occurrence_repository_test.go).
type fakeOccurrenceRepo struct {
	result  []model.Occurrence
	gotAsOf time.Time
	calls   int32
}

func (f *fakeOccurrenceRepo) Upsert(ctx context.Context, data *model.Occurrence) (bool, error) {
	return true, nil
}
func (f *fakeOccurrenceRepo) FindByID(ctx context.Context, id string) (*model.Occurrence, error) {
	return nil, nil
}
func (f *fakeOccurrenceRepo) FindOverdueUnacted(ctx context.Context, asOf time.Time) ([]model.Occurrence, error) {
	atomic.AddInt32(&f.calls, 1)
	f.gotAsOf = asOf
	return f.result, nil
}

func TestSweeper_Tick_PassesInjectedNow(t *testing.T) {
	fixedNow := time.Date(2026, 10, 1, 7, 0, 0, 0, time.UTC)
	repo := &fakeOccurrenceRepo{}

	sw := scheduler.NewSweeper(repo)
	sw.Now = func() time.Time { return fixedNow } // ganti jam asli ke jam palsu, pola yang sama kayak AuthConfig.Now

	if _, err := sw.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	if !repo.gotAsOf.Equal(fixedNow) {
		t.Fatalf("Tick harus kirim jam dari sw.Now(), dapat %v mau %v", repo.gotAsOf, fixedNow)
	}
}

func TestSweeper_Start_TicksThenStopsOnCancel(t *testing.T) {
	repo := &fakeOccurrenceRepo{}
	sw := scheduler.NewSweeper(repo)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		sw.Start(ctx, 5*time.Millisecond) // interval pendek -- cuma buat test, production pakai 60s
		close(done)
	}()

	time.Sleep(30 * time.Millisecond) // kasih kesempatan beberapa tick jalan
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Start tidak berhenti setelah ctx dibatalkan")
	}

	if atomic.LoadInt32(&repo.calls) == 0 {
		t.Fatal("Start harusnya sudah tick minimal sekali dalam 30ms dengan interval 5ms")
	}
}

func (f *fakeOccurrenceRepo) FindByIDs(ctx context.Context, ids []string) (map[string]model.Occurrence, error) {
	return map[string]model.Occurrence{}, nil
}

func (f *fakeOccurrenceRepo) FindForObserver(ctx context.Context, patientID, from, to string) ([]model.ObservedOccurrence, error) {
	return nil, nil
}

func (f *fakeOccurrenceRepo) FindAnchor(ctx context.Context, patientID string, asOf time.Time) (*model.Occurrence, error) {
	return nil, nil
}
