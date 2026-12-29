package repository

import (
	"app-kita/internal/model"
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BackupRepository interface {
	UpsertVault(ctx context.Context, v *model.UserBackupVault) error
	FindVault(ctx context.Context, userID string) (*model.UserBackupVault, error)
	DeleteVault(ctx context.Context, userID string) error

	UpsertGuardianKey(ctx context.Context, g *model.BackupRecoveryGuardian) error
	ListGuardianSummaries(ctx context.Context, patientID string, keyVersion int) ([]model.BackupGuardianSummary, error)
	HasGuardianKeyForLink(ctx context.Context, linkID string, keyVersion int) (bool, error)

	FindActivePendingRecovery(ctx context.Context, userID, requesterDeviceID, linkID string, now time.Time) (*model.BackupRecoveryRequest, error)
	CreateRecoveryRequest(ctx context.Context, req *model.BackupRecoveryRequest) error
	FindRecoveryRequestByID(ctx context.Context, id string) (*model.BackupRecoveryRequest, error)
	ResolveRecoveryRequest(ctx context.Context, id, status string, guardianDeviceID *string, rewrapped, sig []byte, now time.Time) error
	ListIncomingRecoveryRequests(ctx context.Context, guardianUserID, guardianDeviceID string, now time.Time) ([]model.IncomingRecoveryRequestView, error)
	ListOutgoingRecoveryRequests(ctx context.Context, userID, requesterDeviceID string, now time.Time) ([]model.OutgoingRecoveryRequestView, error)
	EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error
}

type backupRepository struct {
	db *gorm.DB
}

func NewBackupRepository(db *gorm.DB) BackupRepository {
	return &backupRepository{db: db}
}

func (r *backupRepository) UpsertVault(ctx context.Context, v *model.UserBackupVault) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"format_version", "key_version", "encrypted_payload",
			"item_count", "control_count", "source_device_id", "updated_at",
		}),
	}).Create(v).Error
}

func (r *backupRepository) FindVault(ctx context.Context, userID string) (*model.UserBackupVault, error) {
	var v model.UserBackupVault
	err := r.db.WithContext(ctx).First(&v, "user_id = ?", userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r *backupRepository) DeleteVault(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", userID).Delete(&model.UserBackupVault{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Delete(&model.BackupRecoveryRequest{}).Error; err != nil {
			return err
		}
		return tx.Exec(`
			DELETE FROM backup_recovery_guardians
			WHERE link_id IN (SELECT id FROM family_links WHERE patient_id = ?)
		`, userID).Error
	})
}

func (r *backupRepository) UpsertGuardianKey(ctx context.Context, g *model.BackupRecoveryGuardian) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "link_id"}, {Name: "observer_device_id"}, {Name: "key_version"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"sender_device_id", "wrapped_backup_key", "wrapped_backup_key_sig", "updated_at",
		}),
	}).Create(g).Error
}

func (r *backupRepository) ListGuardianSummaries(ctx context.Context, patientID string, keyVersion int) ([]model.BackupGuardianSummary, error) {
	var rows []model.BackupGuardianSummary
	err := r.db.WithContext(ctx).Raw(`
		SELECT fl.id AS link_id,
		       fl.observer_id AS observer_id,
		       COALESCE(u.display_name, '') AS observer_name,
		       EXISTS (
		           SELECT 1 FROM backup_recovery_guardians g
		           WHERE g.link_id = fl.id AND g.key_version = ?
		       ) AS ready
		FROM family_links fl
		JOIN users u ON u.id = fl.observer_id
		WHERE fl.patient_id = ?
		  AND fl.status = 'active'
		  AND fl.observer_id IS NOT NULL
		  AND fl.permission_level IN ('VIEW_FULL', 'MANAGE_LIMITED')
		  AND u.deleted_at IS NULL
		ORDER BY ready DESC, fl.activated_at ASC
	`, keyVersion, patientID).Scan(&rows).Error
	if rows == nil {
		rows = []model.BackupGuardianSummary{}
	}
	return rows, err
}

func (r *backupRepository) HasGuardianKeyForLink(ctx context.Context, linkID string, keyVersion int) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.BackupRecoveryGuardian{}).
		Where("link_id = ? AND key_version = ?", linkID, keyVersion).
		Count(&n).Error
	return n > 0, err
}

func (r *backupRepository) FindActivePendingRecovery(
	ctx context.Context, userID, requesterDeviceID, linkID string, now time.Time,
) (*model.BackupRecoveryRequest, error) {
	var req model.BackupRecoveryRequest
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND requester_device_id = ? AND link_id = ? AND status = ? AND expires_at > ?",
			userID, requesterDeviceID, linkID, model.RecoveryStatusPending, now).
		Order("created_at DESC").
		First(&req).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &req, err
}

func (r *backupRepository) CreateRecoveryRequest(ctx context.Context, req *model.BackupRecoveryRequest) error {
	return r.db.WithContext(ctx).Create(req).Error
}

func (r *backupRepository) FindRecoveryRequestByID(ctx context.Context, id string) (*model.BackupRecoveryRequest, error) {
	var req model.BackupRecoveryRequest
	err := r.db.WithContext(ctx).First(&req, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &req, err
}

func (r *backupRepository) ResolveRecoveryRequest(
	ctx context.Context, id, status string, guardianDeviceID *string, rewrapped, sig []byte, now time.Time,
) error {
	return r.db.WithContext(ctx).Model(&model.BackupRecoveryRequest{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":                   status,
			"guardian_device_id":       guardianDeviceID,
			"rewrapped_backup_key":     rewrapped,
			"rewrapped_backup_key_sig": sig,
			"resolved_at":              now,
		}).Error
}

func (r *backupRepository) ListIncomingRecoveryRequests(
	ctx context.Context, guardianUserID, guardianDeviceID string, now time.Time,
) ([]model.IncomingRecoveryRequestView, error) {
	var rows []model.IncomingRecoveryRequestView
	err := r.db.WithContext(ctx).Raw(`
		SELECT r.id,
		       r.link_id,
		       r.user_id AS patient_id,
		       COALESCE(p.display_name, '') AS patient_name,
		       r.key_version,
		       r.requester_device_id,
		       COALESCE(req_dev.device_name, '') AS requester_device_name,
		       req_dev.ed25519_public_key AS requester_ed25519_pub_key,
		       req_dev.x25519_public_key AS requester_x25519_pub_key,
		       req_dev.x25519_public_key_sig AS requester_x25519_sig,
		       COALESCE(g.sender_device_id::text, '') AS sender_device_id,
		       sender_dev.ed25519_public_key AS sender_ed25519_pub_key,
		       g.wrapped_backup_key,
		       g.wrapped_backup_key_sig,
		       r.created_at,
		       r.expires_at
		FROM backup_recovery_requests r
		JOIN users p ON p.id = r.user_id
		JOIN devices req_dev ON req_dev.id = r.requester_device_id
		JOIN backup_recovery_guardians g
		  ON g.link_id = r.link_id
		 AND g.observer_device_id = ?
		 AND g.key_version = r.key_version
		LEFT JOIN devices sender_dev ON sender_dev.id = g.sender_device_id
		WHERE r.guardian_user_id = ?
		  AND r.status = 'pending'
		  AND r.expires_at > ?
		  AND req_dev.x25519_public_key IS NOT NULL
		  AND req_dev.ed25519_public_key IS NOT NULL
		  AND sender_dev.ed25519_public_key IS NOT NULL
		ORDER BY r.created_at DESC
	`, guardianDeviceID, guardianUserID, now).Scan(&rows).Error
	if rows == nil {
		rows = []model.IncomingRecoveryRequestView{}
	}
	return rows, err
}

func (r *backupRepository) ListOutgoingRecoveryRequests(
	ctx context.Context, userID, requesterDeviceID string, now time.Time,
) ([]model.OutgoingRecoveryRequestView, error) {
	var rows []model.OutgoingRecoveryRequestView
	err := r.db.WithContext(ctx).Raw(`
		SELECT r.id,
		       r.link_id,
		       r.guardian_user_id,
		       COALESCE(gu.display_name, '') AS guardian_name,
		       r.key_version,
		       CASE
		           WHEN r.status = 'pending' AND r.expires_at <= ? THEN 'expired'
		           ELSE r.status
		       END AS status,
		       r.rewrapped_backup_key,
		       r.rewrapped_backup_key_sig,
		       r.guardian_device_id,
		       gdev.ed25519_public_key AS guardian_ed25519_pub_key,
		       r.created_at,
		       r.expires_at,
		       r.resolved_at
		FROM backup_recovery_requests r
		JOIN users gu ON gu.id = r.guardian_user_id
		LEFT JOIN devices gdev ON gdev.id = r.guardian_device_id
		WHERE r.user_id = ?
		  AND r.requester_device_id = ?
		ORDER BY r.created_at DESC
		LIMIT 10
	`, now, userID, requesterDeviceID).Scan(&rows).Error
	if rows == nil {
		rows = []model.OutgoingRecoveryRequestView{}
	}
	return rows, err
}

func (r *backupRepository) EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error {
	_, err := NewOutboxRepository(r.db).Enqueue(ctx, r.db, item)
	return err
}
