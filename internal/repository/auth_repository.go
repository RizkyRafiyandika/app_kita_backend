package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AuthRepository interface {
	Transaction(ctx context.Context, fn func(tx AuthRepository) error) error

	CreateUser(ctx context.Context, user *model.User) error
	FindUserByEmail(ctx context.Context, email string) (*model.User, error)
	FindUserByIdentifier(ctx context.Context, identifier string) (*model.User, error)
	FindUserByID(ctx context.Context, id string) (*model.User, error)
	AttachDevice(ctx context.Context, device *model.Device) error
	DetachDevice(ctx context.Context, deviceID string) error
	DetachUserDevices(ctx context.Context, userID string) error
	OtherActiveDevices(ctx context.Context, userID, exceptDeviceID string) ([]string, error)
	SetDeviceActive(ctx context.Context, deviceID string) error
	FindDeviceByID(ctx context.Context, id string) (*model.Device, error)
	DeactivateDevice(ctx context.Context, deviceID string) error
	UpdatePasswordHash(ctx context.Context, userID, hash string) error

	CreateSession(ctx context.Context, session *model.Session) error
	FindSessionByID(ctx context.Context, id string) (*model.Session, error)
	FindSessionForUpdate(ctx context.Context, id string) (*model.Session, error)
	TouchSession(ctx context.Context, id string, now time.Time) error
	RevokeSession(ctx context.Context, id, reason string, now time.Time) error
	RevokeDeviceSessions(ctx context.Context, deviceID, reason string, now time.Time) error
	RevokeUserSessions(ctx context.Context, userID, reason string, now time.Time) error
	RevokeOtherUserSessions(ctx context.Context, userID, exceptSessionID, reason string, now time.Time) error
	OtherSessionDeviceIDs(ctx context.Context, userID, exceptSessionID string) ([]string, error)

	CreateRefreshToken(ctx context.Context, token *model.RefreshToken) error
	FindRefreshTokenForUpdate(ctx context.Context, hash string) (*model.RefreshToken, error)
	MarkRefreshTokenUsed(ctx context.Context, id string, now time.Time) error
	FindUnusedChild(ctx context.Context, parentID string) (*model.RefreshToken, error)
	DeleteExpiredRefreshTokensBefore(ctx context.Context, before time.Time) (int64, error)

	CreateTransfer(ctx context.Context, t *model.DeviceTransfer) error
	FindTransferForUpdate(ctx context.Context, id string) (*model.DeviceTransfer, error)
	FindPendingTransferForUpdate(ctx context.Context, userID string) (*model.DeviceTransfer, error)
	FindPendingIncomingForUpdate(ctx context.Context, fromDeviceID string) (*model.DeviceTransfer, error)
	ResolveTransfer(ctx context.Context, id, status string, now time.Time) error
	DueTransferIDs(ctx context.Context, now time.Time, limit int) ([]string, error)
	SetTransferPublicKey(ctx context.Context, id, publicKey string) error
	SaveTransferPackage(ctx context.Context, transferID string, payload []byte, now time.Time) error
	FindTransferPackage(ctx context.Context, transferID string) ([]byte, error)
	HasTransferPackage(ctx context.Context, transferID string) (bool, error)
	DeleteTransferPackage(ctx context.Context, transferID string) error
	DeleteTransferPackagesBefore(ctx context.Context, before time.Time) (int64, error)
	DeleteResolvedTransfersBefore(ctx context.Context, before time.Time) (int64, error)
	EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error
	PrunePatientPlansOnEmptyTransfer(ctx context.Context, patientID string, now time.Time) (bool, []DismissedOccurrence, error)
	FindActiveObserverIDsForPatient(ctx context.Context, patientID string) ([]string, error)

	// Kode OTP email (auth_email_repository.go).
	SetEmailVerified(ctx context.Context, userID string, at time.Time) error
	CreateEmailOTP(ctx context.Context, otp *model.EmailOTP) error
	InvalidateEmailOTPs(ctx context.Context, userID, purpose string, now time.Time) error
	LatestEmailOTPForUpdate(ctx context.Context, userID, purpose string) (*model.EmailOTP, error)
	CountEmailOTPsSince(ctx context.Context, userID, purpose string, since time.Time) (int64, error)
	IncrementEmailOTPAttempts(ctx context.Context, id string) error
	ConsumeEmailOTP(ctx context.Context, id string, now time.Time) error
	DeleteEmailOTPsBefore(ctx context.Context, before time.Time) (int64, error)
	CreateEmailMessage(ctx context.Context, msg *model.EmailMessage) error
}

type authRepository struct {
	db *gorm.DB
}

func NewAuthRepository(db *gorm.DB) AuthRepository {
	return &authRepository{db: db}
}

func (r *authRepository) Transaction(ctx context.Context, fn func(tx AuthRepository) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&authRepository{db: tx})
	})
}

func (r *authRepository) CreateUser(ctx context.Context, user *model.User) error {
	return r.db.WithContext(ctx).Create(user).Error
}

func (r *authRepository) FindUserByEmail(ctx context.Context, email string) (*model.User, error) {
	var user model.User
	// Akun yang dihapus tidak bisa login lagi (§12.6).
	if err := r.db.WithContext(ctx).First(&user, "email = ? AND deleted_at IS NULL", email).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *authRepository) FindUserByIdentifier(ctx context.Context, identifier string) (*model.User, error) {
	var user model.User
	if err := r.db.WithContext(ctx).First(&user,
		"(email = ? OR lower(username) = lower(?)) AND deleted_at IS NULL",
		identifier, identifier,
	).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *authRepository) FindUserByID(ctx context.Context, id string) (*model.User, error) {
	var user model.User
	if err := r.db.WithContext(ctx).First(&user, "id = ? AND deleted_at IS NULL", id).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *authRepository) AttachDevice(ctx context.Context, device *model.Device) error {
	// INSERT ... ON CONFLICT mengunci baris device sampai transaksi selesai, jadi dua login
	// bersamaan dari device yang sama berjalan bergantian, bukan saling tabrak.
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"user_id", "app_version", "is_active", "last_seen_at"}),
	}).Create(device).Error
}

func (r *authRepository) DetachDevice(ctx context.Context, deviceID string) error {
	return r.db.WithContext(ctx).Model(&model.Device{}).
		Where("id = ?", deviceID).
		Updates(map[string]any{"fcm_token": nil, "is_active": false}).Error
}

func (r *authRepository) DetachUserDevices(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Model(&model.Device{}).
		Where("user_id = ?", userID).
		Updates(map[string]any{"fcm_token": nil, "is_active": false}).Error
}

func (r *authRepository) OtherActiveDevices(ctx context.Context, userID, exceptDeviceID string) ([]string, error) {
	var ids []string
	err := r.db.WithContext(ctx).Model(&model.Device{}).
		Where("user_id = ? AND is_active = true AND id <> ?", userID, exceptDeviceID).
		Pluck("id", &ids).Error
	return ids, err
}

func (r *authRepository) SetDeviceActive(ctx context.Context, deviceID string) error {
	return r.db.WithContext(ctx).Model(&model.Device{}).
		Where("id = ?", deviceID).
		Update("is_active", true).Error
}

func (r *authRepository) CreateSession(ctx context.Context, session *model.Session) error {
	return r.db.WithContext(ctx).Create(session).Error
}

func (r *authRepository) FindSessionByID(ctx context.Context, id string) (*model.Session, error) {
	var session model.Session
	if err := r.db.WithContext(ctx).First(&session, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &session, nil
}

func (r *authRepository) FindSessionForUpdate(ctx context.Context, id string) (*model.Session, error) {
	var session model.Session
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&session, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &session, nil
}

func (r *authRepository) TouchSession(ctx context.Context, id string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.Session{}).
		Where("id = ?", id).
		Update("last_used_at", now).Error
}

func (r *authRepository) RevokeSession(ctx context.Context, id, reason string, now time.Time) error {
	return r.revokeWhere(ctx, "id = ?", id, reason, now)
}

func (r *authRepository) RevokeDeviceSessions(ctx context.Context, deviceID, reason string, now time.Time) error {
	return r.revokeWhere(ctx, "device_id = ?", deviceID, reason, now)
}

func (r *authRepository) RevokeUserSessions(ctx context.Context, userID, reason string, now time.Time) error {
	return r.revokeWhere(ctx, "user_id = ?", userID, reason, now)
}

// revokeWhere hanya menyentuh sesi yang masih aktif, supaya alasan & waktu pencabutan
// pertama tidak tertimpa.
func (r *authRepository) revokeWhere(ctx context.Context, cond string, arg any, reason string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.Session{}).
		Where(cond, arg).
		Where("revoked_at IS NULL").
		Updates(map[string]any{"revoked_at": now, "revoke_reason": reason}).Error
}

func (r *authRepository) CreateRefreshToken(ctx context.Context, token *model.RefreshToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

func (r *authRepository) FindRefreshTokenForUpdate(ctx context.Context, hash string) (*model.RefreshToken, error) {
	var token model.RefreshToken
	// FOR UPDATE: dua refresh bersamaan dengan token yang sama harus antre. Yang kedua akan
	// melihat used_at sudah terisi dan terdeteksi sebagai reuse, bukan ikut lolos.
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&token, "token_hash = ?", hash).Error; err != nil {
		return nil, err
	}
	return &token, nil
}

func (r *authRepository) MarkRefreshTokenUsed(ctx context.Context, id string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.RefreshToken{}).
		Where("id = ?", id).
		Update("used_at", now).Error
}

func (r *authRepository) FindDeviceByID(ctx context.Context, id string) (*model.Device, error) {
	var device model.Device
	if err := r.db.WithContext(ctx).First(&device, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &device, nil
}

func (r *authRepository) DeactivateDevice(ctx context.Context, deviceID string) error {
	return r.db.WithContext(ctx).Model(&model.Device{}).
		Where("id = ?", deviceID).
		Update("is_active", false).Error
}

func (r *authRepository) UpdatePasswordHash(ctx context.Context, userID, hash string) error {
	return r.db.WithContext(ctx).Model(&model.User{}).
		Where("id = ?", userID).
		Update("password_hash", hash).Error
}

func (r *authRepository) RevokeOtherUserSessions(ctx context.Context, userID, exceptSessionID, reason string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.Session{}).
		Where("user_id = ? AND id <> ? AND revoked_at IS NULL", userID, exceptSessionID).
		Updates(map[string]any{"revoked_at": now, "revoke_reason": reason}).Error
}

func (r *authRepository) OtherSessionDeviceIDs(ctx context.Context, userID, exceptSessionID string) ([]string, error) {
	var ids []string
	err := r.db.WithContext(ctx).Model(&model.Session{}).
		Where("user_id = ? AND id <> ? AND revoked_at IS NULL", userID, exceptSessionID).
		Distinct().Pluck("device_id", &ids).Error
	return ids, err
}

func (r *authRepository) FindUnusedChild(ctx context.Context, parentID string) (*model.RefreshToken, error) {
	var token model.RefreshToken
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&token, "parent_id = ? AND used_at IS NULL", parentID).Error; err != nil {
		return nil, err
	}
	return &token, nil
}

func (r *authRepository) CreateTransfer(ctx context.Context, t *model.DeviceTransfer) error {
	return r.db.WithContext(ctx).Create(t).Error
}

func (r *authRepository) FindTransferForUpdate(ctx context.Context, id string) (*model.DeviceTransfer, error) {
	var t model.DeviceTransfer
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&t, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *authRepository) FindPendingTransferForUpdate(ctx context.Context, userID string) (*model.DeviceTransfer, error) {
	var t model.DeviceTransfer
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&t, "user_id = ? AND status = ?", userID, model.TransferPending).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *authRepository) FindPendingIncomingForUpdate(ctx context.Context, fromDeviceID string) (*model.DeviceTransfer, error) {
	var t model.DeviceTransfer
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		First(&t, "from_device_id = ? AND status = ?", fromDeviceID, model.TransferPending).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *authRepository) ResolveTransfer(ctx context.Context, id, status string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.DeviceTransfer{}).
		Where("id = ?", id).
		Updates(map[string]any{"status": status, "resolved_at": now}).Error
}

func (r *authRepository) DueTransferIDs(ctx context.Context, now time.Time, limit int) ([]string, error) {
	var ids []string
	err := r.db.WithContext(ctx).Model(&model.DeviceTransfer{}).
		Where("status = ? AND auto_approve_at <= ?", model.TransferPending, now).
		Order("auto_approve_at").Limit(limit).
		Pluck("id", &ids).Error
	return ids, err
}

func (r *authRepository) SetTransferPublicKey(ctx context.Context, id, publicKey string) error {
	return r.db.WithContext(ctx).Model(&model.DeviceTransfer{}).
		Where("id = ?", id).
		Update("recipient_public_key", publicKey).Error
}

func (r *authRepository) SaveTransferPackage(ctx context.Context, transferID string, payload []byte, now time.Time) error {
	// Approve hanya sekali per transfer (pending -> completed), tapi tetap timpa kalau ada: titipan
	// terbaru yang berlaku.
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "transfer_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"payload", "created_at"}),
	}).Create(&model.DeviceTransferPackage{TransferID: transferID, Payload: payload, CreatedAt: now}).Error
}

func (r *authRepository) FindTransferPackage(ctx context.Context, transferID string) ([]byte, error) {
	var p model.DeviceTransferPackage
	if err := r.db.WithContext(ctx).First(&p, "transfer_id = ?", transferID).Error; err != nil {
		return nil, err
	}
	return p.Payload, nil
}

func (r *authRepository) HasTransferPackage(ctx context.Context, transferID string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.DeviceTransferPackage{}).
		Where("transfer_id = ?", transferID).Count(&n).Error
	return n > 0, err
}

func (r *authRepository) DeleteTransferPackage(ctx context.Context, transferID string) error {
	return r.db.WithContext(ctx).Where("transfer_id = ?", transferID).
		Delete(&model.DeviceTransferPackage{}).Error
}

func (r *authRepository) DeleteTransferPackagesBefore(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Where("created_at < ?", before).Delete(&model.DeviceTransferPackage{})
	return res.RowsAffected, res.Error
}

func (r *authRepository) DeleteExpiredRefreshTokensBefore(ctx context.Context, before time.Time) (int64, error) {
	// FK parent_id memakai ON DELETE SET NULL, jadi penghapusan token lama aman untuk rantai rotasi.
	res := r.db.WithContext(ctx).Where("expires_at < ?", before).Delete(&model.RefreshToken{})
	return res.RowsAffected, res.Error
}

func (r *authRepository) DeleteResolvedTransfersBefore(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).
		Where("status <> ? AND resolved_at IS NOT NULL AND resolved_at < ?", model.TransferPending, before).
		Delete(&model.DeviceTransfer{})
	return res.RowsAffected, res.Error
}

func (r *authRepository) EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error {
	_, err := NewOutboxRepository(r.db).Enqueue(ctx, r.db, item)
	return err
}

func (r *authRepository) PrunePatientPlansOnEmptyTransfer(ctx context.Context, patientID string, now time.Time) (bool, []DismissedOccurrence, error) {
	return PruneAllActivePlans(r.db.WithContext(ctx), patientID, now)
}

func (r *authRepository) FindActiveObserverIDsForPatient(ctx context.Context, patientID string) ([]string, error) {
	return NewFamilyLinkRepository(r.db).FindActiveObserverIDs(ctx, patientID)
}
