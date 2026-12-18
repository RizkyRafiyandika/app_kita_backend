package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type FamilyLinkRepository interface {
	Transaction(ctx context.Context, fn func(tx FamilyLinkRepository) error) error

	Create(ctx context.Context, link *model.FamilyLink) error
	FindByID(ctx context.Context, id string) (*model.FamilyLink, error)
	FindPendingByCodeHash(ctx context.Context, hash string) (*model.FamilyLink, error)
	FindActiveLink(ctx context.Context, patientID, observerID string) (*model.FamilyLink, error)
	Update(ctx context.Context, link *model.FamilyLink) error
	// ListObserverViews: semua relasi milik Patient beserta nama Observer, terbaru dulu (§12.6).
	ListObserverViews(ctx context.Context, patientID string) ([]model.ObserverView, error)
	// ListObservedViews: relasi claimed/active di mana user ini Observer, beserta nama Patient.
	ListObservedViews(ctx context.Context, observerID string) ([]model.ObservedPatientView, error)
	// TouchLastViewed mencatat bacaan Observer, paling sering sekali per menit per link.
	TouchLastViewed(ctx context.Context, linkID string, now time.Time) error
	// EnqueueOutbox menulis notifikasi dalam transaksi yang sama dengan perubahan relasi.
	EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error
	FindActiveObserverIDs(ctx context.Context, patientID string) ([]string, error)
	FindActiveObservers(ctx context.Context, patientID string) ([]model.ActiveObserver, error)
	// SetMutedWhileOffline mengatur apakah pengulangan pengingat saat HP Patient offline dibisukan
	// untuk relasi Observer ini (otomatis di-reset ke false saat Patient kembali sync).
	SetMutedWhileOffline(ctx context.Context, linkID string, muted bool) error
	InsertAudit(ctx context.Context, a *model.PermissionAudit) error
	// CancelPendingProposalsByLink membatalkan proposal pending milik link saat revoke (§12.6,
	// §14.8), dalam transaksi yang sama supaya tak ada proposal lolos setelah hak dicabut.
	CancelPendingProposalsByLink(ctx context.Context, linkID string, now time.Time) error
}

type familyLinkRepository struct {
	db *gorm.DB
}

func NewFamilyLinkRepository(db *gorm.DB) FamilyLinkRepository {
	return &familyLinkRepository{db: db}
}

func (r *familyLinkRepository) Transaction(ctx context.Context, fn func(tx FamilyLinkRepository) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&familyLinkRepository{db: tx})
	})
}

func (r *familyLinkRepository) Create(ctx context.Context, link *model.FamilyLink) error {
	return r.db.WithContext(ctx).Create(link).Error
}

func (r *familyLinkRepository) FindByID(ctx context.Context, id string) (*model.FamilyLink, error) {
	var link model.FamilyLink
	if err := r.db.WithContext(ctx).First(&link, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &link, nil
}

func (r *familyLinkRepository) FindPendingByCodeHash(ctx context.Context, hash string) (*model.FamilyLink, error) {
	var link model.FamilyLink
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("invite_code_hash = ? AND status = ?", hash, model.LinkPending).
		First(&link).Error; err != nil {
		return nil, err
	}
	return &link, nil
}

func (r *familyLinkRepository) FindActiveLink(ctx context.Context, patientID, observerID string) (*model.FamilyLink, error) {
	var link model.FamilyLink
	if err := r.db.WithContext(ctx).
		Where("patient_id = ? AND observer_id = ? AND status = ?", patientID, observerID, model.LinkActive).
		First(&link).Error; err != nil {
		return nil, err
	}
	return &link, nil
}

func (r *familyLinkRepository) Update(ctx context.Context, link *model.FamilyLink) error {
	return r.db.WithContext(ctx).Save(link).Error
}

func (r *familyLinkRepository) ListObserverViews(ctx context.Context, patientID string) ([]model.ObserverView, error) {
	var views []model.ObserverView
	err := r.db.WithContext(ctx).
		Table("family_links AS l").
		Select(`l.id AS link_id, COALESCE(l.observer_id::text, '') AS observer_id,
			COALESCE(u.display_name, '') AS observer_name, l.permission_level, l.status,
			l.created_at, l.activated_at, l.last_viewed_at`).
		Joins("LEFT JOIN users u ON u.id = l.observer_id").
		Where("l.patient_id = ?", patientID).
		Order("l.created_at DESC").
		Scan(&views).Error
	return views, err
}

func (r *familyLinkRepository) ListObservedViews(ctx context.Context, observerID string) ([]model.ObservedPatientView, error) {
	var views []model.ObservedPatientView
	err := r.db.WithContext(ctx).
		Table("family_links AS l").
		Select(`l.id AS link_id, l.patient_id, COALESCE(u.display_name, '') AS patient_name,
			l.permission_level, l.status, l.activated_at`).
		Joins("JOIN users u ON u.id = l.patient_id").
		Where("l.observer_id = ? AND l.status IN ?", observerID, []string{model.LinkClaimed, model.LinkActive}).
		Order("l.created_at DESC").
		Scan(&views).Error
	return views, err
}

func (r *familyLinkRepository) TouchLastViewed(ctx context.Context, linkID string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.FamilyLink{}).
		Where("id = ? AND (last_viewed_at IS NULL OR last_viewed_at < ?)", linkID, now.Add(-time.Minute)).
		Update("last_viewed_at", now).Error
}

func (r *familyLinkRepository) EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error {
	_, err := NewOutboxRepository(r.db).Enqueue(ctx, r.db, item)
	return err
}

func (r *familyLinkRepository) InsertAudit(ctx context.Context, a *model.PermissionAudit) error {
	return r.db.WithContext(ctx).Create(a).Error
}

func (r *familyLinkRepository) FindActiveObserverIDs(ctx context.Context, patientID string) ([]string, error) {
	var ids []string
	err := r.db.WithContext(ctx).
		Model(&model.FamilyLink{}).
		Where("patient_id = ? AND status = ? AND observer_id IS NOT NULL", patientID, model.LinkActive).
		Pluck("observer_id", &ids).Error
	return ids, err
}

func (r *familyLinkRepository) FindActiveObservers(ctx context.Context, patientID string) ([]model.ActiveObserver, error) {
	var rows []model.ActiveObserver
	err := r.db.WithContext(ctx).
		Model(&model.FamilyLink{}).
		Select("id, observer_id, permission_level, muted_while_offline").
		Where("patient_id = ? AND status = ? AND observer_id IS NOT NULL", patientID, model.LinkActive).
		Scan(&rows).Error
	return rows, err
}

func (r *familyLinkRepository) SetMutedWhileOffline(ctx context.Context, linkID string, muted bool) error {
	return r.db.WithContext(ctx).Model(&model.FamilyLink{}).
		Where("id = ?", linkID).
		Update("muted_while_offline", muted).Error
}

func (r *familyLinkRepository) CancelPendingProposalsByLink(ctx context.Context, linkID string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.EditProposal{}).
		Where("link_id = ? AND status = ?", linkID, model.ProposalPending).
		Updates(map[string]any{"status": model.ProposalCancelled, "resolved_at": now}).Error
}
