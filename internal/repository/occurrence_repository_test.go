package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOccurrenceRepository_UpsertIsIdempotent(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	deviceID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at) VALUES (?, ?, '1.0', true, now())`,
		deviceID, userID).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	repo := repository.NewOccurrenceRepository(tx)
	occID := uuid.NewString()
	itemID := uuid.NewString()
	dueAt := time.Now().Truncate(time.Second)

	occ := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 1,
	}

	// Kirim dua kali, persis skenario sync §14.9: "kirim dua kali = count tetap sama".
	if _, err := repo.Upsert(ctx, occ); err != nil {
		t.Fatalf("upsert pertama: %v", err)
	}
	if _, err := repo.Upsert(ctx, occ); err != nil {
		t.Fatalf("upsert kedua (sama persis): %v", err)
	}

	var count int64
	if err := tx.Model(&model.Occurrence{}).Where("patient_id = ? AND item_id = ? AND due_at = ?", userID, itemID, dueAt).
		Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("idempotensi gagal: dapat %d baris, mau 1", count)
	}
}

func TestOccurrenceRepository_UpsertRejectsStaleClientRev(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	deviceID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at) VALUES (?, ?, '1.0', true, now())`,
		deviceID, userID).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	repo := repository.NewOccurrenceRepository(tx)
	occID := uuid.NewString()
	itemID := uuid.NewString()
	dueAt := time.Now().Truncate(time.Second)

	base := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 5, Outcome: model.OutcomeNone,
	}
	if _, err := repo.Upsert(ctx, base); err != nil {
		t.Fatalf("upsert awal (rev 5): %v", err)
	}

	// client_rev LEBIH KECIL (3 < 5) -- §14.9 "tolak baris dengan client_rev <= yang tersimpan".
	// Diterapkan: rejection sekarang bersyarat "lebih besar", baris dengan rev sama (<=) ditolak.
	stale := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 3, Outcome: model.OutcomeTaken,
	}
	accepted, err := repo.Upsert(ctx, stale)
	if err != nil {
		t.Fatalf("upsert stale (bukan error, cuma di-skip): %v", err)
	}
	if accepted {
		t.Fatal("upsert stale (rev 3 < 5) harus accepted=false")
	}

	got, err := repo.FindByID(ctx, occID)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.Outcome != model.OutcomeNone || got.ClientRev != 5 {
		t.Fatalf("baris basi (rev 3) tidak boleh menimpa -- dapat outcome=%s rev=%d, mau NONE/5",
			got.Outcome, got.ClientRev)
	}

	// client_rev LEBIH BESAR (9 > 5) -- harus diterima.
	newer := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 9, Outcome: model.OutcomeTaken,
	}
	accepted2, err := repo.Upsert(ctx, newer)
	if err != nil {
		t.Fatalf("upsert newer: %v", err)
	}
	if !accepted2 {
		t.Fatal("upsert newer (rev 9 > 5) harus accepted=true")
	}
	got, err = repo.FindByID(ctx, occID)
	if err != nil {
		t.Fatalf("find setelah newer: %v", err)
	}
	if got.Outcome != model.OutcomeTaken || got.ClientRev != 9 {
		t.Fatalf("baris baru (rev 9) harus menang -- dapat outcome=%s rev=%d, mau TAKEN/9",
			got.Outcome, got.ClientRev)
	}
}

// TestOccurrenceRepository_FindOverdueUnacted adalah query inti sweeper (§12.5). 4 baris
// disiapkan, cuma 1 yang BOLEH muncul -- membuktikan 3 syarat sekaligus: belum ditandai, sudah
// lewat jendela, dan horizon_until Patient-nya cukup buat disimpulkan (§9.4).
func TestOccurrenceRepository_FindOverdueUnacted(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	deviceID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at, horizon_until) VALUES (?, ?, 'x', now(), now() + interval '7 days')`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at) VALUES (?, ?, '1.0', true, now())`,
		deviceID, userID).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	// User kedua, horizon_until-nya BELUM nyampe due_at -- buat kasus "server belum tau jadwalnya".
	userNoHorizonID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at, horizon_until) VALUES (?, ?, 'x', now(), now() - interval '1 day')`,
		userNoHorizonID, userNoHorizonID+"@test.local").Error; err != nil {
		t.Fatalf("seed user tanpa horizon: %v", err)
	}
	deviceNoHorizonID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at) VALUES (?, ?, '1.0', true, now())`,
		deviceNoHorizonID, userNoHorizonID).Error; err != nil {
		t.Fatalf("seed device tanpa horizon: %v", err)
	}

	now := time.Now().Truncate(time.Second)
	newOcc := func(due time.Time, outcome, patientID, deviceID string) *model.Occurrence {
		return &model.Occurrence{
			ID: uuid.NewString(), PatientID: patientID, ItemID: uuid.NewString(),
			DueAt: due, WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(due),
			OriginDevice: deviceID, Outcome: outcome,
		}
	}

	repo := repository.NewOccurrenceRepository(tx)

	overdueUnacted := newOcc(now.Add(-3*time.Hour), model.OutcomeNone, userID, deviceID)
	overdueButTaken := newOcc(now.Add(-3*time.Hour), model.OutcomeTaken, userID, deviceID)
	notYetDue := newOcc(now.Add(1*time.Hour), model.OutcomeNone, userID, deviceID)
	overdueButNoHorizon := newOcc(now.Add(-3*time.Hour), model.OutcomeNone, userNoHorizonID, deviceNoHorizonID)

	for _, o := range []*model.Occurrence{overdueUnacted, overdueButTaken, notYetDue, overdueButNoHorizon} {
		if _, err := repo.Upsert(ctx, o); err != nil {
			t.Fatalf("seed occurrence %s: %v", o.ID, err)
		}
	}

	got, err := repo.FindOverdueUnacted(ctx, now)
	if err != nil {
		t.Fatalf("FindOverdueUnacted: %v", err)
	}

	if len(got) != 1 {
		ids := make([]string, len(got))
		for i, o := range got {
			ids[i] = o.ID
		}
		t.Fatalf("mau 1 hasil, dapat %d: %v", len(got), ids)
	}
	if got[0].ID != overdueUnacted.ID {
		t.Fatalf("yang muncul harus overdueUnacted (%s), dapat %s", overdueUnacted.ID, got[0].ID)
	}
}
