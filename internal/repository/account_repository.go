package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AccountRepository: siklus hidup akun (§12.6) -- hapus akun dan penghapusan permanennya.
// Menyentuh beberapa tabel sekaligus, jadi semua langkahnya lewat satu transaksi.
type AccountRepository interface {
	Transaction(ctx context.Context, fn func(tx AccountRepository) error) error

	// FindActiveUserForUpdate: user yang belum dihapus, dikunci sampai transaksi selesai.
	FindActiveUserForUpdate(ctx context.Context, id string) (*model.User, error)
	MarkDeleted(ctx context.Context, id string, now time.Time) error
	RevokeAllSessions(ctx context.Context, userID, reason string, now time.Time) error
	DetachAllDevices(ctx context.Context, userID string) error

	// OpenLinksOf: relasi pending/claimed/active di mana user ini Patient ATAU Observer.
	OpenLinksOf(ctx context.Context, userID string) ([]model.FamilyLink, error)
	RevokeLink(ctx context.Context, linkID string, now time.Time) error
	CancelPendingProposalsByLink(ctx context.Context, linkID string, now time.Time) error
	InsertAudit(ctx context.Context, a *model.PermissionAudit) error
	EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error
	// DropUnsentOutbox: notifikasi yang belum terkirim ke user ini tidak relevan lagi.
	DropUnsentOutbox(ctx context.Context, userID string) error

	// PurgeCandidates: id user yang dihapus sebelum cutoff, paling banyak limit.
	PurgeCandidates(ctx context.Context, cutoff time.Time, limit int) ([]string, error)
	// Purge menghapus permanen satu user. Baris yang menunjuk user ini tanpa ON DELETE CASCADE
	// (pin_attempts.actor_id, edit_proposals.proposed_by) dihapus lebih dulu.
	Purge(ctx context.Context, userID string) error
}

type accountRepository struct {
	db *gorm.DB
}

func NewAccountRepository(db *gorm.DB) AccountRepository {
	return &accountRepository{db: db}
}

func (r *accountRepository) Transaction(ctx context.Context, fn func(tx AccountRepository) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&accountRepository{db: tx})
	})
}

func (r *accountRepository) FindActiveUserForUpdate(ctx context.Context, id string) (*model.User, error) {
	var u model.User
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&u, "id = ? AND deleted_at IS NULL", id).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *accountRepository) MarkDeleted(ctx context.Context, id string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", id).Update("deleted_at", now).Error
}

func (r *accountRepository) RevokeAllSessions(ctx context.Context, userID, reason string, now time.Time) error {
	return NewAuthRepository(r.db).RevokeUserSessions(ctx, userID, reason, now)
}

func (r *accountRepository) DetachAllDevices(ctx context.Context, userID string) error {
	return NewAuthRepository(r.db).DetachUserDevices(ctx, userID)
}

func (r *accountRepository) OpenLinksOf(ctx context.Context, userID string) ([]model.FamilyLink, error) {
	var links []model.FamilyLink
	err := r.db.WithContext(ctx).
		Where("(patient_id = ? OR observer_id = ?) AND status IN ?", userID, userID,
			[]string{model.LinkPending, model.LinkClaimed, model.LinkActive}).
		Find(&links).Error
	return links, err
}

func (r *accountRepository) RevokeLink(ctx context.Context, linkID string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.FamilyLink{}).Where("id = ?", linkID).
		Updates(map[string]any{"status": model.LinkRevoked, "revoked_at": now, "invite_code_hash": nil}).Error
}

func (r *accountRepository) CancelPendingProposalsByLink(ctx context.Context, linkID string, now time.Time) error {
	return NewFamilyLinkRepository(r.db).CancelPendingProposalsByLink(ctx, linkID, now)
}

func (r *accountRepository) InsertAudit(ctx context.Context, a *model.PermissionAudit) error {
	return r.db.WithContext(ctx).Create(a).Error
}

func (r *accountRepository) EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error {
	_, err := NewOutboxRepository(r.db).Enqueue(ctx, r.db, item)
	return err
}

func (r *accountRepository) DropUnsentOutbox(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).
		Where("target_user_id = ? AND sent_at IS NULL", userID).
		Delete(&model.NotificationOutbox{}).Error
}

func (r *accountRepository) PurgeCandidates(ctx context.Context, cutoff time.Time, limit int) ([]string, error) {
	var ids []string
	err := r.db.WithContext(ctx).Model(&model.User{}).
		Where("deleted_at IS NOT NULL AND deleted_at < ?", cutoff).
		Order("deleted_at").
		Limit(limit).
		Pluck("id", &ids).Error
	return ids, err
}

func (r *accountRepository) Purge(ctx context.Context, userID string) error {
	db := r.db.WithContext(ctx)
	if err := db.Where("actor_id = ?", userID).Delete(&model.PinAttempt{}).Error; err != nil {
		return err
	}
	if err := db.Where("proposed_by = ?", userID).Delete(&model.EditProposal{}).Error; err != nil {
		return err
	}
	if err := db.Where("target_user_id = ?", userID).Delete(&model.NotificationOutbox{}).Error; err != nil {
		return err
	}
	// Sisanya (device, sesi, refresh token, item, occurrence, link, kenari, PIN milik Patient,
	// proposal untuk Patient) ikut terhapus lewat ON DELETE CASCADE.
	return db.Where("id = ?", userID).Delete(&model.User{}).Error
}
