package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"app-kita/internal/testdb"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Test ini memakai Postgres asli karena bug yang dijaganya hanya muncul dengan semantik rollback
// sungguhan: fakeManageRepo.Transaction tidak pernah me-rollback apa pun.
func TestManageDB_FailedPinAttemptsPersist_RateLimitAfter5(t *testing.T) {
	ctx := context.Background()
	tx := testdb.Tx(t, testdb.Open(t))

	patient := testdb.User(t, tx)
	observer := testdb.User(t, tx)
	linkID := testdb.Link(t, tx, patient, observer, model.LinkActive, model.LevelManageLimited)

	svc := service.NewManageService(repository.NewManageRepository(tx), repository.NewFamilyLinkRepository(tx))
	if err := svc.SetPin(ctx, patient, "1234"); err != nil {
		t.Fatalf("SetPin: %v", err)
	}

	req := func(pin string) model.CreateProposalRequest {
		return model.CreateProposalRequest{
			ID: uuid.NewString(), LinkID: linkID, ItemID: uuid.NewString(),
			Field: model.FieldStockCount, ProposedValue: json.RawMessage(`{"stock_count":30}`), Pin: pin,
		}
	}

	for i := 1; i <= 5; i++ {
		if _, err := svc.CreateProposal(ctx, observer, req("0000")); !errors.Is(err, service.ErrPinWrong) {
			t.Fatalf("percobaan %d: mau ErrPinWrong, dapat %v", i, err)
		}
	}

	var failed int64
	tx.Model(&model.PinAttempt{}).Where("patient_id = ? AND succeeded = false", patient).Count(&failed)
	if failed != 5 {
		t.Fatalf("5 percobaan gagal harus tersimpan di pin_attempts, tersimpan %d", failed)
	}

	// Ke-6 dengan PIN benar tetap diblokir sebelum bcrypt (§14.11).
	if _, err := svc.CreateProposal(ctx, observer, req("1234")); !errors.Is(err, service.ErrPinRateLimited) {
		t.Fatalf("percobaan ke-6: mau ErrPinRateLimited, dapat %v", err)
	}
}

func TestLinkDB_ClaimExpiredCode_PersistsExpiredStatus(t *testing.T) {
	ctx := context.Background()
	tx := testdb.Tx(t, testdb.Open(t))

	patient := testdb.User(t, tx)
	observer := testdb.User(t, tx)
	svc := service.NewFamilyLinkService(repository.NewFamilyLinkRepository(tx), repository.NewUserRepository(tx))

	inv, err := svc.Invite(ctx, patient)
	if err != nil {
		t.Fatalf("Invite: %v", err)
	}
	if err := tx.Exec(`UPDATE family_links SET expires_at = now() - interval '1 minute' WHERE id = ?`, inv.LinkID).Error; err != nil {
		t.Fatalf("mundurkan expires_at: %v", err)
	}

	if _, err := svc.Claim(ctx, observer, inv.Code); !errors.Is(err, service.ErrInviteExpired) {
		t.Fatalf("mau ErrInviteExpired, dapat %v", err)
	}

	var link model.FamilyLink
	if err := tx.First(&link, "id = ?", inv.LinkID).Error; err != nil {
		t.Fatalf("baca link: %v", err)
	}
	if link.Status != model.LinkExpired || link.InviteCodeHash != nil {
		t.Fatalf("link harus tersimpan expired tanpa hash, dapat status=%s hash=%v", link.Status, link.InviteCodeHash)
	}
}

type manageDBFixture struct {
	tx                      *gorm.DB
	links                   service.FamilyLinkService
	manage                  service.ManageService
	patient, observer, link string
}

func newManageDBFixture(t *testing.T) manageDBFixture {
	t.Helper()
	tx := testdb.Tx(t, testdb.Open(t))
	f := manageDBFixture{tx: tx}
	f.patient = testdb.User(t, tx)
	f.observer = testdb.User(t, tx)
	f.link = testdb.Link(t, tx, f.patient, f.observer, model.LinkActive, model.LevelManageLimited)
	linkRepo := repository.NewFamilyLinkRepository(tx)
	f.links = service.NewFamilyLinkService(linkRepo, repository.NewUserRepository(tx))
	f.manage = service.NewManageService(repository.NewManageRepository(tx), linkRepo)
	if err := f.manage.SetPin(context.Background(), f.patient, "1234"); err != nil {
		t.Fatalf("SetPin: %v", err)
	}
	return f
}

func (f manageDBFixture) propose(t *testing.T) string {
	t.Helper()
	p, err := f.manage.CreateProposal(context.Background(), f.observer, model.CreateProposalRequest{
		ID: uuid.NewString(), LinkID: f.link, ItemID: uuid.NewString(),
		Field: model.FieldScheduleTimes, ProposedValue: json.RawMessage(`{"times":["08:00"]}`), Pin: "1234",
	})
	if err != nil {
		t.Fatalf("CreateProposal: %v", err)
	}
	return p.ID
}

func (f manageDBFixture) status(t *testing.T, id string) string {
	t.Helper()
	var p model.EditProposal
	if err := f.tx.First(&p, "id = ?", id).Error; err != nil {
		t.Fatalf("baca proposal: %v", err)
	}
	return p.Status
}

// §14.11 "Selesai kalau": revoke link saat proposal masih pending -> proposal ikut cancelled.
func TestManageDB_RevokeAndDowngrade_CancelPendingProposals(t *testing.T) {
	ctx := context.Background()

	f := newManageDBFixture(t)
	id := f.propose(t)
	if err := f.links.SetLevel(ctx, f.patient, f.link, model.LevelViewFull); err != nil {
		t.Fatalf("turun level: %v", err)
	}
	if got := f.status(t, id); got != model.ProposalCancelled {
		t.Fatalf("turun level: proposal harus cancelled, dapat %s", got)
	}

	g := newManageDBFixture(t)
	id = g.propose(t)
	if err := g.links.Revoke(ctx, g.patient, g.link); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if got := g.status(t, id); got != model.ProposalCancelled {
		t.Fatalf("revoke: proposal harus cancelled, dapat %s", got)
	}
}

// Keputusan Patient atas proposal yang ternyata sudah lewat 48 jam ditolak, tapi status
// 'expired' + audit-nya tetap tersimpan (pola denied, sama dengan H1).
func TestManageDB_ResolveExpired_PersistsExpired(t *testing.T) {
	f := newManageDBFixture(t)
	id := f.propose(t)
	f.tx.Exec(`UPDATE edit_proposals SET expires_at = now() - interval '1 minute' WHERE id = ?`, id)

	if err := f.manage.Resolve(context.Background(), f.patient, id, model.ProposalApplied); !errors.Is(err, service.ErrProposalState) {
		t.Fatalf("mau ErrProposalState, dapat %v", err)
	}
	if got := f.status(t, id); got != model.ProposalExpired {
		t.Fatalf("status harus tersimpan expired, dapat %s", got)
	}
	var audits int64
	f.tx.Model(&model.PermissionAudit{}).Where("proposal_id = ? AND action = ?", id, model.AuditProposalExpired).Count(&audits)
	if audits != 1 {
		t.Fatalf("kedaluwarsa harus diaudit, dapat %d", audits)
	}
}

func TestManageDB_ApplyAndExpireOverdue(t *testing.T) {
	ctx := context.Background()
	f := newManageDBFixture(t)

	applied := f.propose(t)
	if err := f.manage.Resolve(ctx, f.patient, applied, model.ProposalApplied); err != nil {
		t.Fatalf("apply: %v", err)
	}
	var result model.NotificationOutbox
	if err := f.tx.First(&result, "dedupe_key = ?", "proposal_result:"+applied).Error; err != nil || result.TargetUserID != f.observer {
		t.Fatalf("pengusul harus dikabari hasilnya: %+v err=%v", result, err)
	}

	stale := f.propose(t)
	f.tx.Exec(`UPDATE edit_proposals SET expires_at = now() - interval '1 minute' WHERE id = ?`, stale)
	n, err := f.manage.ExpireOverdue(ctx)
	if err != nil || n != 1 {
		t.Fatalf("ExpireOverdue: n=%d err=%v", n, err)
	}
	if got := f.status(t, stale); got != model.ProposalExpired {
		t.Fatalf("status = %s, mau expired", got)
	}
	if got := f.status(t, applied); got != model.ProposalApplied {
		t.Fatalf("proposal yang sudah applied tidak boleh tersentuh, dapat %s", got)
	}
}
