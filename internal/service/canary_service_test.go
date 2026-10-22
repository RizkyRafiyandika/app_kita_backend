package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/service"
	"context"
	"errors"
	"testing"
	"time"
)

type fakeCanaryRepo struct {
	inserted []model.CanaryPing
	agg      []model.ReliabilityBucket
	gotSince time.Time
	gotOnMs  int64
}

func (f *fakeCanaryRepo) Upsert(ctx context.Context, p *model.CanaryPing) error {
	f.inserted = append(f.inserted, *p)
	return nil
}
func (f *fakeCanaryRepo) AggregateByManufacturer(ctx context.Context, since time.Time, onTimeMs int64) ([]model.ReliabilityBucket, error) {
	f.gotSince = since
	f.gotOnMs = onTimeMs
	return f.agg, nil
}

func TestCanary_Ingest_ComputesDriftAndNormalizes(t *testing.T) {
	ctx := context.Background()
	repo := &fakeCanaryRepo{}
	svc := service.NewCanaryService(repo)

	sched := time.Date(2026, 10, 14, 7, 0, 0, 0, time.UTC)
	fired := sched.Add(90 * time.Second) // telat 90 detik
	err := svc.Ingest(ctx, "user-1", model.CanaryPingRequest{
		ID:           "0192b3c4-aaaa-7000-8000-00000000000a",
		ScheduledAt:  sched,
		FiredAt:      &fired,
		Manufacturer: "  Xiaomi ",
	})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if len(repo.inserted) != 1 {
		t.Fatalf("mau 1 insert, dapat %d", len(repo.inserted))
	}
	got := repo.inserted[0]
	if got.DriftMs == nil || *got.DriftMs != 90_000 {
		t.Fatalf("drift = %v ms, mau 90000", got.DriftMs)
	}
	if got.Manufacturer != "xiaomi" {
		t.Fatalf("manufacturer = %q, mau 'xiaomi' (dinormalisasi)", got.Manufacturer)
	}
	if got.AndroidVersion != "unknown" {
		t.Fatalf("android_version kosong harus jadi 'unknown', dapat %q", got.AndroidVersion)
	}
	if got.UserID != "user-1" {
		t.Fatalf("user_id harus dari token, dapat %q", got.UserID)
	}
}

func TestCanary_Ingest_RejectsBadInput(t *testing.T) {
	ctx := context.Background()
	svc := service.NewCanaryService(&fakeCanaryRepo{})

	// id bukan UUID
	now := time.Now()
	if err := svc.Ingest(ctx, "u", model.CanaryPingRequest{ID: "bukan-uuid", ScheduledAt: now, FiredAt: &now}); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("id invalid harus ErrValidation, dapat %v", err)
	}
	// waktu kosong
	if err := svc.Ingest(ctx, "u", model.CanaryPingRequest{ID: "0192b3c4-aaaa-7000-8000-00000000000a"}); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("waktu kosong harus ErrValidation, dapat %v", err)
	}
	// "terlewat" untuk kenari yang belum jatuh tempo
	if err := svc.Ingest(ctx, "u", model.CanaryPingRequest{ID: "0192b3c4-aaaa-7000-8000-00000000000a", ScheduledAt: now.Add(time.Hour)}); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("terlewat sebelum jatuh tempo harus ErrValidation, dapat %v", err)
	}
}

func TestCanary_Reliability_UsesTwoMinuteThreshold(t *testing.T) {
	ctx := context.Background()
	repo := &fakeCanaryRepo{agg: []model.ReliabilityBucket{{Manufacturer: "xiaomi", Total: 10, OnTime: 8, OnTimePercent: 80}}}
	svc := service.NewCanaryService(repo)

	since := time.Now().Add(-7 * 24 * time.Hour)
	buckets, err := svc.Reliability(ctx, since)
	if err != nil {
		t.Fatalf("reliability: %v", err)
	}
	if len(buckets) != 1 || buckets[0].OnTimePercent != 80 {
		t.Fatalf("agregat diteruskan salah: %+v", buckets)
	}
	// Ambang on-time harus ±2 menit = 120000 ms (§17).
	if repo.gotOnMs != 120_000 {
		t.Fatalf("onTimeMs = %d, mau 120000 (2 menit)", repo.gotOnMs)
	}
}

// M15: kenari yang tidak berbunyi dilaporkan dengan fired_at null dan tersimpan tanpa drift.
func TestCanary_Ingest_MissedCanary(t *testing.T) {
	repo := &fakeCanaryRepo{}
	err := service.NewCanaryService(repo).Ingest(context.Background(), "u", model.CanaryPingRequest{
		ID: "0192b3c4-aaaa-7000-8000-00000000000a", ScheduledAt: time.Now().Add(-3 * time.Hour),
	})
	if err != nil {
		t.Fatalf("ingest kenari terlewat: %v", err)
	}
	if got := repo.inserted[0]; got.FiredAt != nil || got.DriftMs != nil {
		t.Fatalf("kenari terlewat harus tanpa fired_at/drift: %+v", got)
	}
}
