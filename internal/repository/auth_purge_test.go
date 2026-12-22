package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/testdb"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAuthRepo_PurgeExpiredRefreshTokensAndResolvedTransfers(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	repo := repository.NewAuthRepository(tx)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	userID := testdb.User(t, tx)
	devA := testdb.Device(t, tx, userID, now)
	devB := testdb.Device(t, tx, userID, now)
	// nonaktifkan devB agar tidak melanggar satu perangkat aktif bila ada index parsial
	tx.Exec(`UPDATE devices SET is_active = false WHERE id = ?`, devB)

	sessID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO sessions (id, user_id, device_id, created_at, last_used_at)
		VALUES (?, ?, ?, ?, ?)`, sessID, userID, devA, now, now).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	oldTok := uuid.NewString()
	childTok := uuid.NewString()
	if err := tx.Exec(`INSERT INTO refresh_tokens (id, session_id, token_hash, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?)`, oldTok, sessID, "hash-old-"+oldTok, now.Add(-48*time.Hour), now.Add(-72*time.Hour)).Error; err != nil {
		t.Fatalf("seed old refresh token: %v", err)
	}
	if err := tx.Exec(`INSERT INTO refresh_tokens (id, session_id, token_hash, expires_at, created_at, parent_id)
		VALUES (?, ?, ?, ?, ?, ?)`, childTok, sessID, "hash-new-"+childTok, now.Add(24*time.Hour), now, oldTok).Error; err != nil {
		t.Fatalf("seed child refresh token: %v", err)
	}

	deletedTokens, err := repo.DeleteExpiredRefreshTokensBefore(ctx, now.Add(-24*time.Hour))
	if err != nil || deletedTokens < 1 {
		t.Fatalf("DeleteExpiredRefreshTokensBefore = (%d, %v), mau >= 1", deletedTokens, err)
	}
	var oldCount int64
	tx.Model(&model.RefreshToken{}).Where("id = ?", oldTok).Count(&oldCount)
	if oldCount != 0 {
		t.Fatalf("token kedaluwarsa harus terhapus")
	}
	var child model.RefreshToken
	if err := tx.First(&child, "id = ?", childTok).Error; err != nil {
		t.Fatalf("token aktif tidak boleh ikut terhapus: %v", err)
	}
	if child.ParentID != nil {
		t.Fatalf("parent_id token anak harus menjadi NULL setelah induk dihapus, dapat %v", *child.ParentID)
	}

	// device_transfers: 1 selesai lama (hapus + cascade paket), 1 selesai baru (simpan), 1 pending (simpan).
	oldTr := uuid.NewString()
	recentTr := uuid.NewString()
	pendingTr := uuid.NewString()
	oldResolved := now.Add(-40 * 24 * time.Hour)
	recentResolved := now.Add(-5 * 24 * time.Hour)
	for _, row := range []struct {
		id       string
		status   string
		resolved *time.Time
	}{
		{oldTr, model.TransferCompleted, &oldResolved},
		{recentTr, model.TransferRejected, &recentResolved},
		{pendingTr, model.TransferPending, nil},
	} {
		if err := tx.Exec(`INSERT INTO device_transfers (id, user_id, from_device_id, to_device_id, status, auto_approve_at, created_at, resolved_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			row.id, userID, devA, devB, row.status, now.Add(24*time.Hour), now.Add(-45*24*time.Hour), row.resolved).Error; err != nil {
			t.Fatalf("seed transfer %s: %v", row.status, err)
		}
	}
	if err := repo.SaveTransferPackage(ctx, oldTr, []byte("AKT2dummy"), now.Add(-40*24*time.Hour)); err != nil {
		t.Fatalf("seed transfer package: %v", err)
	}

	deletedTr, err := repo.DeleteResolvedTransfersBefore(ctx, now.Add(-30*24*time.Hour))
	if err != nil || deletedTr < 1 {
		t.Fatalf("DeleteResolvedTransfersBefore = (%d, %v), mau >= 1", deletedTr, err)
	}
	var remaining []string
	tx.Model(&model.DeviceTransfer{}).Where("user_id = ?", userID).Pluck("id", &remaining)
	if len(remaining) != 2 {
		t.Fatalf("hanya transfer selesai >30 hari yang boleh dihapus, sisa=%v", remaining)
	}
	if hasPkg, err := repo.HasTransferPackage(ctx, oldTr); err != nil || hasPkg {
		t.Fatalf("paket transfer lama harus ikut terhapus cascade, hasPkg=%v err=%v", hasPkg, err)
	}
}
