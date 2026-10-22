package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCanaryRepository_AggregateByManufacturer(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	repo := repository.NewCanaryRepository(tx)
	now := time.Now().UTC()

	// xiaomi: 4 kenari terjadwal -- 2 on-time (<=2mnt), 1 telat (5mnt), 1 tidak berbunyi.
	// oppo: 1 on-time. Kenari yang tidak berbunyi WAJIB ikut di penyebut (M15).
	seed := []struct {
		mfr     string
		driftMs *int64
	}{
		{"xiaomi", ptr(int64(1000))},    // on-time
		{"xiaomi", ptr(int64(119_000))}, // on-time (tepat < 2mnt)
		{"xiaomi", ptr(int64(300_000))}, // telat
		{"xiaomi", nil},                 // tidak berbunyi
		{"oppo", ptr(int64(0))},         // on-time
	}
	missedID := ""
	for _, s := range seed {
		p := &model.CanaryPing{
			ID: uuid.NewString(), UserID: userID, ScheduledAt: now, DriftMs: s.driftMs,
			Manufacturer: s.mfr, AndroidVersion: "14", AppVersion: "1.0", CreatedAt: now,
		}
		if s.driftMs != nil {
			fired := now.Add(time.Duration(*s.driftMs) * time.Millisecond)
			p.FiredAt = &fired
		} else {
			missedID = p.ID
		}
		if err := repo.Upsert(ctx, p); err != nil {
			t.Fatalf("upsert: %v", err)
		}
	}

	buckets, err := repo.AggregateByManufacturer(ctx, now.Add(-time.Hour), (2 * time.Minute).Milliseconds())
	if err != nil {
		t.Fatalf("aggregate: %v", err)
	}

	by := map[string]model.ReliabilityBucket{}
	for _, b := range buckets {
		by[b.Manufacturer] = b
	}
	x := by["xiaomi"]
	if x.Total != 4 || x.OnTime != 2 || x.Late != 1 || x.Missed != 1 || x.OnTimePercent != 50 {
		t.Fatalf("xiaomi = %+v, mau total4 on2 late1 missed1 50%%", x)
	}

	// Laporan "terlewat" yang belakangan ternyata berbunyi terlambat boleh diperbarui...
	late := now.Add(10 * time.Minute)
	drift := int64(600_000)
	if err := repo.Upsert(ctx, &model.CanaryPing{ID: missedID, UserID: userID, ScheduledAt: now, FiredAt: &late, DriftMs: &drift}); err != nil {
		t.Fatalf("upsert ulang: %v", err)
	}
	// ...tapi laporan berbunyi tidak pernah ditimpa jadi terlewat.
	if err := repo.Upsert(ctx, &model.CanaryPing{ID: missedID, UserID: userID, ScheduledAt: now}); err != nil {
		t.Fatalf("upsert terlewat: %v", err)
	}
	var stored model.CanaryPing
	tx.First(&stored, "id = ?", missedID)
	if stored.FiredAt == nil || *stored.DriftMs != drift {
		t.Fatalf("laporan berbunyi harus bertahan: %+v", stored)
	}
	o := by["oppo"]
	if o.Total != 1 || o.OnTime != 1 || o.OnTimePercent != 100 {
		t.Fatalf("oppo = %+v, mau total1 on1 100%%", o)
	}
}

func ptr[T any](v T) *T { return &v }
