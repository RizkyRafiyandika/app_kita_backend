package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFamilyLinkRepository_FindActiveLink_OnlyActive(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	patientID := uuid.NewString()
	observerID := uuid.NewString()
	for _, id := range []string{patientID, observerID} {
		if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
			id, id+"@test.local").Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	repo := repository.NewFamilyLinkRepository(tx)

	// Link berstatus 'claimed' -> belum boleh dianggap aktif oleh ReBAC.
	claimed := &model.FamilyLink{
		ID: uuid.NewString(), PatientID: patientID, ObserverID: &observerID,
		PermissionLevel: model.LevelViewBasic, Status: model.LinkClaimed, CreatedAt: time.Now(),
	}
	if err := repo.Create(ctx, claimed); err != nil {
		t.Fatalf("create claimed: %v", err)
	}
	if _, err := repo.FindActiveLink(ctx, patientID, observerID); err == nil {
		t.Fatal("FindActiveLink tidak boleh menemukan link 'claimed'")
	}

	// Aktifkan -> sekarang FindActiveLink menemukannya.
	now := time.Now()
	claimed.Status = model.LinkActive
	claimed.ActivatedAt = &now
	if err := repo.Update(ctx, claimed); err != nil {
		t.Fatalf("update active: %v", err)
	}
	got, err := repo.FindActiveLink(ctx, patientID, observerID)
	if err != nil {
		t.Fatalf("FindActiveLink setelah aktif: %v", err)
	}
	if got.ID != claimed.ID {
		t.Fatalf("link salah: %s", got.ID)
	}

	// Revoke -> FindActiveLink tidak menemukannya lagi (dasar revoke seketika di tingkat query).
	claimed.Status = model.LinkRevoked
	claimed.RevokedAt = &now
	if err := repo.Update(ctx, claimed); err != nil {
		t.Fatalf("update revoked: %v", err)
	}
	if _, err := repo.FindActiveLink(ctx, patientID, observerID); err == nil {
		t.Fatal("FindActiveLink tidak boleh menemukan link 'revoked'")
	}
}

func TestFamilyLinkRepository_FindPendingByCodeHash(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	patientID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		patientID, patientID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	repo := repository.NewFamilyLinkRepository(tx)
	hash := "deadbeef"
	exp := time.Now().Add(15 * time.Minute)
	link := &model.FamilyLink{
		ID: uuid.NewString(), PatientID: patientID, InviteCodeHash: &hash,
		PermissionLevel: model.LevelViewBasic, Status: model.LinkPending, ExpiresAt: &exp, CreatedAt: time.Now(),
	}
	if err := repo.Create(ctx, link); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := repo.FindPendingByCodeHash(ctx, hash)
	if err != nil {
		t.Fatalf("find by hash: %v", err)
	}
	if got.ID != link.ID {
		t.Fatalf("link salah: %s", got.ID)
	}

	// Setelah tidak pending (claimed), tidak ditemukan lagi lewat hash.
	got.Status = model.LinkClaimed
	if err := repo.Update(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := repo.FindPendingByCodeHash(ctx, hash); err == nil {
		t.Fatal("link non-pending tidak boleh ditemukan via FindPendingByCodeHash")
	}
}
