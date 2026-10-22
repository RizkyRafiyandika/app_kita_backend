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
