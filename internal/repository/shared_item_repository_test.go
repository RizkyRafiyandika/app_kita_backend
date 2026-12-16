package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestSharedItemRepository_UpsertIsIdempotent(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	repo := repository.NewSharedItemRepository(tx)
	itemID := uuid.NewString()
	label := "Obat Tekanan Darah"

	item := &model.SharedItem{ID: itemID, PatientID: userID, PublicLabel: &label, IsActive: true}

	if _, err := repo.Upsert(ctx, item); err != nil {
		t.Fatalf("upsert pertama: %v", err)
	}
	if _, err := repo.Upsert(ctx, item); err != nil {
		t.Fatalf("upsert kedua (sama persis): %v", err)
	}

	var count int64
	if err := tx.Model(&model.SharedItem{}).Where("id = ?", itemID).Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("idempotensi gagal: dapat %d baris, mau 1", count)
	}

	got, err := repo.FindByID(ctx, itemID)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.PublicLabel == nil || *got.PublicLabel != label {
		t.Fatalf("public_label tidak sesuai setelah upsert: %+v", got.PublicLabel)
	}
}

func TestSharedItemRepository_PriorityOnlyOverwrittenWhenSent(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	repo := repository.NewSharedItemRepository(tx)
	itemID := uuid.NewString()
	priorityOf := func() string {
		var p string
		if err := tx.Raw(`SELECT priority FROM shared_items WHERE id = ?`, itemID).Scan(&p).Error; err != nil {
			t.Fatalf("baca priority: %v", err)
		}
		return p
	}

	if _, err := repo.Upsert(ctx, &model.SharedItem{ID: itemID, PatientID: userID, IsActive: true}); err != nil {
		t.Fatalf("upsert tanpa priority: %v", err)
	}
	if got := priorityOf(); got != model.PriorityNormal {
		t.Fatalf("baris baru tanpa priority harus NORMAL, dapat %s", got)
	}

	urgent := model.PriorityUrgent
	if _, err := repo.Upsert(ctx, &model.SharedItem{ID: itemID, PatientID: userID, IsActive: true, Priority: &urgent}); err != nil {
		t.Fatalf("upsert URGENT: %v", err)
	}
	if got := priorityOf(); got != model.PriorityUrgent {
		t.Fatalf("priority yang dikirim harus tersimpan, dapat %s", got)
	}

	if _, err := repo.Upsert(ctx, &model.SharedItem{ID: itemID, PatientID: userID, IsActive: true}); err != nil {
		t.Fatalf("upsert ulang tanpa priority: %v", err)
	}
	if got := priorityOf(); got != model.PriorityUrgent {
		t.Fatalf("tanpa priority di request, nilai lama dipertahankan; dapat %s", got)
	}
}

func TestSharedItemRepository_UpsertPersistsIsActiveFalse(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	repo := repository.NewSharedItemRepository(tx)
	itemID := uuid.NewString()

	if _, err := repo.Upsert(ctx, &model.SharedItem{ID: itemID, PatientID: userID, IsActive: true}); err != nil {
		t.Fatalf("upsert aktif: %v", err)
	}
	if _, err := repo.Upsert(ctx, &model.SharedItem{ID: itemID, PatientID: userID, IsActive: false}); err != nil {
		t.Fatalf("upsert nonaktif: %v", err)
	}

	got, err := repo.FindByID(ctx, itemID)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.IsActive {
		t.Fatalf("item yang dihapus harus is_active=false, dapat true")
	}
}
