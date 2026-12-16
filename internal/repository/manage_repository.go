package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ManageRepository interface {
	Transaction(ctx context.Context, fn func(tx ManageRepository) error) error

	// --- manage PIN (users) ---
	SetManagePin(ctx context.Context, patientID, hash string, now time.Time) error
	// GetManagePinHashForUpdate sama dengan GetManagePinHash, tapi mengunci baris user sampai
	// transaksi selesai. Wajib dipanggil di dalam Transaction.
	GetManagePinHashForUpdate(ctx context.Context, patientID string) (hash string, set bool, err error)
	GetDisplayName(ctx context.Context, userID string) (string, error)

	// --- pin_attempts (rate limit) ---
	CountRecentFailedAttempts(ctx context.Context, patientID, actorID string, since time.Time) (int64, error)
	InsertAttempt(ctx context.Context, a *model.PinAttempt) error

	// --- edit_proposals ---
	CreateProposal(ctx context.Context, p *model.EditProposal) error
	FindProposalByID(ctx context.Context, id string) (*model.EditProposal, error)
	ListPendingByPatient(ctx context.Context, patientID string, now time.Time) ([]model.EditProposal, error)
	// ResolveProposal set status + resolved_at hanya kalau masih pending (hindari balapan).
	ResolveProposal(ctx context.Context, id, status string, now time.Time) (bool, error)
	// ExpireOverdue menandai proposal pending yang sudah lewat expires_at menjadi 'expired' dan
	// mengembalikan baris yang berubah (untuk audit + notifikasi ke pengusul).
	ExpireOverdue(ctx context.Context, now time.Time) ([]model.EditProposal, error)

	// InsertAudit mencatat keputusan proposal di permission_audit (§12.6).
	InsertAudit(ctx context.Context, a *model.PermissionAudit) error

	// EnqueueOutbox menulis satu notifikasi outbox dalam transaksi yang sama (reuse pola outbox).
	EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error
}

type manageRepository struct {
	db *gorm.DB
}

func NewManageRepository(db *gorm.DB) ManageRepository {
	return &manageRepository{db: db}
}

func (r *manageRepository) Transaction(ctx context.Context, fn func(tx ManageRepository) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&manageRepository{db: tx})
	})
}

func (r *manageRepository) SetManagePin(ctx context.Context, patientID, hash string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.User{}).
		Where("id = ?", patientID).
		Updates(map[string]any{"manage_pin_hash": hash, "manage_pin_set_at": now}).Error
}

func (r *manageRepository) GetManagePinHashForUpdate(ctx context.Context, patientID string) (string, bool, error) {
	var u model.User
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Select("manage_pin_hash").First(&u, "id = ?", patientID).Error; err != nil {
		return "", false, err
	}
	if u.ManagePinHash == nil {
		return "", false, nil
	}
	return *u.ManagePinHash, true, nil
}

func (r *manageRepository) GetDisplayName(ctx context.Context, userID string) (string, error) {
	var u model.User
	if err := r.db.WithContext(ctx).Select("display_name").First(&u, "id = ?", userID).Error; err != nil {
		return "", err
	}
	return u.DisplayName, nil
}

func (r *manageRepository) CountRecentFailedAttempts(ctx context.Context, patientID, actorID string, since time.Time) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.PinAttempt{}).
		Where("patient_id = ? AND actor_id = ? AND succeeded = false AND attempted_at >= ?", patientID, actorID, since).
		Count(&n).Error
	return n, err
}

func (r *manageRepository) InsertAttempt(ctx context.Context, a *model.PinAttempt) error {
	return r.db.WithContext(ctx).Create(a).Error
}

func (r *manageRepository) CreateProposal(ctx context.Context, p *model.EditProposal) error {
	return r.db.WithContext(ctx).Create(p).Error
}

func (r *manageRepository) FindProposalByID(ctx context.Context, id string) (*model.EditProposal, error) {
	var p model.EditProposal
	if err := r.db.WithContext(ctx).First(&p, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *manageRepository) ListPendingByPatient(ctx context.Context, patientID string, now time.Time) ([]model.EditProposal, error) {
	var rows []model.EditProposal
	// hanya yang masih pending DAN belum lewat expires_at -- yang kedaluwarsa tidak ditampilkan
	// sebagai "menunggu" walau belum sempat di-sweep jadi 'expired'.
	err := r.db.WithContext(ctx).
		Where("patient_id = ? AND status = ? AND expires_at > ?", patientID, model.ProposalPending, now).
		Order("created_at").
		Find(&rows).Error
	return rows, err
}

func (r *manageRepository) ResolveProposal(ctx context.Context, id, status string, now time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&model.EditProposal{}).
		Where("id = ? AND status = ?", id, model.ProposalPending).
		Updates(map[string]any{"status": status, "resolved_at": now})
	return res.RowsAffected > 0, res.Error
}

func (r *manageRepository) ExpireOverdue(ctx context.Context, now time.Time) ([]model.EditProposal, error) {
	var rows []model.EditProposal
	err := r.db.WithContext(ctx).Raw(`
		UPDATE edit_proposals SET status = ?, resolved_at = ?
		WHERE status = ? AND expires_at <= ?
		RETURNING *`,
		model.ProposalExpired, now, model.ProposalPending, now,
	).Scan(&rows).Error
	return rows, err
}

func (r *manageRepository) InsertAudit(ctx context.Context, a *model.PermissionAudit) error {
	return r.db.WithContext(ctx).Create(a).Error
}

func (r *manageRepository) EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error {
	// Reuse OutboxRepository terikat db yang sama (tx kalau dipanggil dari dalam Transaction).
	_, err := NewOutboxRepository(r.db).Enqueue(ctx, r.db, item)
	return err
}
