package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSyncRepository_Sync_UpsertsAndTouchesTimestamps(t *testing.T) {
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

	repo := repository.NewSyncRepository(tx)
	now := time.Now().UTC().Truncate(time.Second)
	horizon := now.Add(14 * 24 * time.Hour)

	itemID := uuid.NewString()
	occID := uuid.NewString()

	in := repository.SyncInput{
		PatientID:    userID,
		DeviceID:     deviceID,
		Now:          now,
		HorizonUntil: horizon,
		Items: []model.SharedItem{
			{ID: itemID, PatientID: "INI-HARUS-DIABAIKAN", IsActive: true},
		},
		Occurrences: []model.Occurrence{
			{
				ID: occID, PatientID: "INI-JUGA-HARUS-DIABAIKAN", ItemID: itemID,
				DueAt: now.Add(time.Hour), WindowMin: 120, LocalLabel: "07:00",
				LocalDate: model.DateOnly(now), ClientRev: 1,
			},
		},
	}

	result, err := repo.Sync(ctx, in)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if result.Accepted != 2 {
		t.Fatalf("mau accepted=2 (1 item + 1 occurrence), dapat %d", result.Accepted)
	}
	if len(result.Rejected) != 0 {
		t.Fatalf("mau 0 rejected, dapat %v", result.Rejected)
	}

	// IDOR: patient_id yang di body HARUS diabaikan, diganti punya token.
	var item model.SharedItem
	if err := tx.First(&item, "id = ?", itemID).Error; err != nil {
		t.Fatalf("find item: %v", err)
	}
	if item.PatientID != userID {
		t.Fatalf("item.PatientID harus %s (dari token), dapat %s", userID, item.PatientID)
	}

	var occ model.Occurrence
	if err := tx.First(&occ, "id = ?", occID).Error; err != nil {
		t.Fatalf("find occurrence: %v", err)
	}
	if occ.PatientID != userID {
		t.Fatalf("occ.PatientID harus %s (dari token), dapat %s", userID, occ.PatientID)
	}
	if occ.OriginDevice != deviceID {
		t.Fatalf("occ.OriginDevice harus %s (dari token), dapat %s", deviceID, occ.OriginDevice)
	}

	var user model.User
	if err := tx.First(&user, "id = ?", userID).Error; err != nil {
		t.Fatalf("find user: %v", err)
	}
	if user.HorizonUntil == nil || !user.HorizonUntil.Equal(horizon) {
		t.Fatalf("users.horizon_until harus %v, dapat %v", horizon, user.HorizonUntil)
	}
	if user.LastSyncAt == nil || !user.LastSyncAt.Equal(now) {
		t.Fatalf("users.last_sync_at harus %v, dapat %v", now, user.LastSyncAt)
	}

	var device model.Device
	if err := tx.First(&device, "id = ?", deviceID).Error; err != nil {
		t.Fatalf("find device: %v", err)
	}
	if !device.LastSeenAt.Equal(now) {
		t.Fatalf("devices.last_seen_at harus %v, dapat %v", now, device.LastSeenAt)
	}
}

func TestSyncRepository_Sync_IsAtomic(t *testing.T) {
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

	repo := repository.NewSyncRepository(tx)
	now := time.Now().UTC().Truncate(time.Second)

	goodItemID := uuid.NewString()
	badOccID := uuid.NewString()

	in := repository.SyncInput{
		PatientID:    userID,
		DeviceID:     deviceID,
		Now:          now,
		HorizonUntil: now.Add(time.Hour),
		Items: []model.SharedItem{
			{ID: goodItemID, IsActive: true}, // baris ini SAH
		},
		Occurrences: []model.Occurrence{
			{
				ID: badOccID, ItemID: uuid.NewString(),
				DueAt: now.Add(time.Hour), WindowMin: 120, LocalLabel: "07:00",
				LocalDate: model.DateOnly(now), ClientRev: 1,
				Outcome: "INI-BUKAN-OUTCOME-SAH", // -- langgar CHECK constraint, bikin batch gagal
			},
		},
	}

	if _, err := repo.Sync(ctx, in); err == nil {
		t.Fatal("Sync dengan outcome tidak sah harusnya gagal, tapi tidak error")
	}

	// Baris SAH (item) yang dikirim di batch yang SAMA harus ikut ROLLBACK juga -- satu
	// transaksi, satu baris rusak = semuanya batal (§14.9).
	var count int64
	if err := tx.Model(&model.SharedItem{}).Where("id = ?", goodItemID).Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatalf("item yang sah tidak boleh ikut tersimpan kalau batch-nya gagal, dapat %d baris", count)
	}
}
