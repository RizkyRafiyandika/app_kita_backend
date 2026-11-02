package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/testdb"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestAuthRepository_Transfers(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	userID := testdb.User(t, tx)
	from := testdb.Device(t, tx, userID, now)
	to := testdb.Device(t, tx, userID, now)
	repo := repository.NewAuthRepository(tx)

	pending := &model.DeviceTransfer{
		ID: uuid.NewString(), UserID: userID, FromDeviceID: from, ToDeviceID: to,
		Status: model.TransferPending, AutoApproveAt: now.Add(-time.Minute), CreatedAt: now,
	}
	if err := repo.CreateTransfer(ctx, pending); err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}
	// Savepoint: pelanggaran unique index tidak membatalkan transaksi test.
	err := tx.Transaction(func(inner *gorm.DB) error {
		return repository.NewAuthRepository(inner).CreateTransfer(ctx, &model.DeviceTransfer{
			ID: uuid.NewString(), UserID: userID, FromDeviceID: from, ToDeviceID: to,
			Status: model.TransferPending, AutoApproveAt: now, CreatedAt: now,
		})
	})
	if err == nil {
		t.Fatal("permintaan pending kedua untuk akun yang sama harus ditolak DB")
	}

	if got, err := repo.FindPendingTransferForUpdate(ctx, userID); err != nil || got.ID != pending.ID {
		t.Fatalf("FindPendingTransferForUpdate = %+v, %v", got, err)
	}
	if got, err := repo.FindPendingIncomingForUpdate(ctx, from); err != nil || got.ID != pending.ID {
		t.Fatalf("FindPendingIncomingForUpdate = %+v, %v", got, err)
	}
	ids, err := repo.DueTransferIDs(ctx, now, 10)
	if err != nil || len(ids) != 1 || ids[0] != pending.ID {
		t.Fatalf("DueTransferIDs = %v, %v", ids, err)
	}

	if err := repo.ResolveTransfer(ctx, pending.ID, model.TransferCompleted, now); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindTransferForUpdate(ctx, pending.ID)
	if err != nil || got.Status != model.TransferCompleted || got.ResolvedAt == nil {
		t.Fatalf("setelah resolve = %+v, %v", got, err)
	}
	if ids, _ := repo.DueTransferIDs(ctx, now, 10); len(ids) != 0 {
		t.Fatalf("yang sudah selesai tidak boleh jatuh tempo lagi: %v", ids)
	}
	// Sudah tidak ada yang pending: boleh minta lagi.
	if err := repo.CreateTransfer(ctx, &model.DeviceTransfer{
		ID: uuid.NewString(), UserID: userID, FromDeviceID: from, ToDeviceID: to,
		Status: model.TransferPending, AutoApproveAt: now, CreatedAt: now,
	}); err != nil {
		t.Fatalf("permintaan baru setelah selesai: %v", err)
	}

	// Push ke HP tertentu (HP lama yang dipindahkan) tersimpan dengan target_device_id.
	if err := repo.EnqueueOutbox(ctx, &model.NotificationOutbox{
		ID: uuid.NewString(), TargetUserID: userID, TargetDeviceID: &from, DedupeKey: "session_moved:" + pending.ID,
		Payload: model.NotifPayload{Title: "T", Body: "B"},
	}); err != nil {
		t.Fatalf("EnqueueOutbox: %v", err)
	}
	var target string
	if err := tx.Raw(`SELECT target_device_id FROM notification_outbox WHERE dedupe_key = ?`, "session_moved:"+pending.ID).Scan(&target).Error; err != nil || target != from {
		t.Fatalf("target_device_id = %q, %v", target, err)
	}
}

// Alasan pencabutan dibatasi CHECK; refresh token mencatat induknya untuk grace window.
func TestAuthRepository_RevokeReasonAndParent(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()
	now := time.Now().UTC()

	userID := testdb.User(t, tx)
	deviceID := testdb.Device(t, tx, userID, now)
	repo := repository.NewAuthRepository(tx)
	session := &model.Session{ID: uuid.NewString(), UserID: userID, DeviceID: deviceID, CreatedAt: now, LastUsedAt: now}
	if err := repo.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}

	parent := &model.RefreshToken{ID: uuid.NewString(), SessionID: session.ID, TokenHash: uuid.NewString(), ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	if err := repo.CreateRefreshToken(ctx, parent); err != nil {
		t.Fatal(err)
	}
	child := &model.RefreshToken{ID: uuid.NewString(), SessionID: session.ID, TokenHash: uuid.NewString(), ExpiresAt: now.Add(time.Hour), CreatedAt: now, ParentID: &parent.ID}
	if err := repo.CreateRefreshToken(ctx, child); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.FindUnusedChild(ctx, parent.ID); err != nil || got.ID != child.ID {
		t.Fatalf("FindUnusedChild = %+v, %v", got, err)
	}
	if err := repo.MarkRefreshTokenUsed(ctx, child.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FindUnusedChild(ctx, parent.ID); err != gorm.ErrRecordNotFound {
		t.Fatalf("anak yang sudah dipakai tidak boleh ditemukan, err = %v", err)
	}

	err := tx.Transaction(func(inner *gorm.DB) error {
		return repository.NewAuthRepository(inner).RevokeSession(ctx, session.ID, "dicuri_alien", now)
	})
	if err == nil {
		t.Fatal("revoke_reason di luar daftar harus ditolak CHECK")
	}
	if err := repo.RevokeSession(ctx, session.ID, model.RevokeMoved, now); err != nil {
		t.Fatalf("revoke moved: %v", err)
	}
}
