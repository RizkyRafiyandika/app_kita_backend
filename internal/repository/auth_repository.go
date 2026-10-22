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
	FindUserByID(ctx context.Context, id string) (*model.User, error)

	// AttachDevice membuat device atau memindahkannya ke user ini, tanpa menyentuh fcm_token.
	AttachDevice(ctx context.Context, device *model.Device) error
	// DetachDevice mengosongkan fcm_token dan menonaktifkan device supaya HP yang sudah
	// logout tidak lagi menerima alert.
	DetachDevice(ctx context.Context, deviceID string) error
	DetachUserDevices(ctx context.Context, userID string) error
	// OtherActiveDevices: device aktif milik user selain exceptDeviceID (§12.4).
	OtherActiveDevices(ctx context.Context, userID, exceptDeviceID string) ([]string, error)
	SetDeviceActive(ctx context.Context, deviceID string) error

	CreateSession(ctx context.Context, session *model.Session) error
	FindSessionByID(ctx context.Context, id string) (*model.Session, error)
	FindSessionForUpdate(ctx context.Context, id string) (*model.Session, error)
	TouchSession(ctx context.Context, id string, now time.Time) error
	RevokeSession(ctx context.Context, id, reason string, now time.Time) error
	RevokeDeviceSessions(ctx context.Context, deviceID, reason string, now time.Time) error
	RevokeUserSessions(ctx context.Context, userID, reason string, now time.Time) error

	CreateRefreshToken(ctx context.Context, token *model.RefreshToken) error
	FindRefreshTokenForUpdate(ctx context.Context, hash string) (*model.RefreshToken, error)
	MarkRefreshTokenUsed(ctx context.Context, id string, now time.Time) error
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
