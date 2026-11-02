package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/testdb"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Kunci publik HP tujuan dan ciphertext dari HP lama (data obat ikut pindah, auth.md §1.11).
func TestAuthRepository_TransferPackage(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	userID := testdb.User(t, tx)
	from := testdb.Device(t, tx, userID, now)
	to := testdb.Device(t, tx, userID, now)
	repo := repository.NewAuthRepository(tx)

	key := "a2V5LXB1Ymxpaw=="
	tr := &model.DeviceTransfer{
		ID: uuid.NewString(), UserID: userID, FromDeviceID: from, ToDeviceID: to,
		Status: model.TransferPending, AutoApproveAt: now.Add(time.Hour), CreatedAt: now,
		RecipientPublicKey: &key,
	}
	if err := repo.CreateTransfer(ctx, tr); err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}
	newKey := "a2V5LWJhcnU="
	if err := repo.SetTransferPublicKey(ctx, tr.ID, newKey); err != nil {
		t.Fatalf("SetTransferPublicKey: %v", err)
	}
	if got, _ := repo.FindTransferForUpdate(ctx, tr.ID); got.RecipientPublicKey == nil || *got.RecipientPublicKey != newKey {
		t.Fatalf("recipient_public_key = %v", got.RecipientPublicKey)
	}
	// CHECK panjang: kolom ini bukan tempat titip data sembarangan.
	err := tx.Transaction(func(inner *gorm.DB) error {
		return repository.NewAuthRepository(inner).SetTransferPublicKey(ctx, tr.ID, strings.Repeat("A", 513))
	})
	if err == nil {
		t.Fatal("kunci lebih dari 512 karakter harus ditolak CHECK")
	}

	if has, err := repo.HasTransferPackage(ctx, tr.ID); err != nil || has {
		t.Fatalf("belum ada paket: has=%v err=%v", has, err)
	}
	if _, err := repo.FindTransferPackage(ctx, tr.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("FindTransferPackage kosong = %v, mau ErrRecordNotFound", err)
	}

	payload := []byte{0x00, 0x01, 0xfe, 0xff, 'x'}
	if err := repo.SaveTransferPackage(ctx, tr.ID, payload, now.Add(-8*24*time.Hour)); err != nil {
		t.Fatalf("SaveTransferPackage: %v", err)
	}
	// Disimpan ulang (timpa) tidak melanggar primary key.
	if err := repo.SaveTransferPackage(ctx, tr.ID, payload, now.Add(-8*24*time.Hour)); err != nil {
		t.Fatalf("SaveTransferPackage ulang: %v", err)
	}
	got, err := repo.FindTransferPackage(ctx, tr.ID)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("FindTransferPackage = %v, %v", got, err)
	}
	if has, _ := repo.HasTransferPackage(ctx, tr.ID); !has {
		t.Fatal("has_package harus true")
	}

	// Paket lain yang masih baru tidak ikut terhapus janitor.
	fresh := &model.DeviceTransfer{
		ID: uuid.NewString(), UserID: userID, FromDeviceID: from, ToDeviceID: to,
		Status: model.TransferCompleted, AutoApproveAt: now, CreatedAt: now, ResolvedAt: &now,
	}
	if err := repo.CreateTransfer(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveTransferPackage(ctx, fresh.ID, []byte("baru"), now); err != nil {
		t.Fatal(err)
	}
	n, err := repo.DeleteTransferPackagesBefore(ctx, now.Add(-7*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("DeleteTransferPackagesBefore = %d, %v", n, err)
	}
	if has, _ := repo.HasTransferPackage(ctx, tr.ID); has {
		t.Fatal("paket lebih dari 7 hari harus terhapus")
	}
	if has, _ := repo.HasTransferPackage(ctx, fresh.ID); !has {
		t.Fatal("paket baru tidak boleh ikut terhapus")
	}

	// Ack idempoten.
	for i := 0; i < 2; i++ {
		if err := repo.DeleteTransferPackage(ctx, fresh.ID); err != nil {
			t.Fatalf("DeleteTransferPackage #%d: %v", i, err)
		}
	}
	if has, _ := repo.HasTransferPackage(ctx, fresh.ID); has {
		t.Fatal("paket harus terhapus setelah ack")
	}

	// Transfer dihapus (mis. akun dihapus) -> paketnya ikut (ON DELETE CASCADE).
	if err := repo.SaveTransferPackage(ctx, fresh.ID, []byte("y"), now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`DELETE FROM device_transfers WHERE id = ?`, fresh.ID).Error; err != nil {
		t.Fatal(err)
	}
	if has, _ := repo.HasTransferPackage(ctx, fresh.ID); has {
		t.Fatal("paket harus ikut terhapus bersama transfernya")
	}
}
