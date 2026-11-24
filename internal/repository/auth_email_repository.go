package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (r *authRepository) SetEmailVerified(ctx context.Context, userID string, at time.Time) error {
	return r.db.WithContext(ctx).Model(&model.User{}).
		Where("id = ? AND email_verified_at IS NULL", userID).
		Update("email_verified_at", at).Error
}

func (r *authRepository) CreateEmailOTP(ctx context.Context, otp *model.EmailOTP) error {
	return r.db.WithContext(ctx).Create(otp).Error
}

// InvalidateEmailOTPs menandai semua kode purpose ini yang belum terpakai sebagai terpakai, supaya
// hanya kode terbaru yang berlaku.
func (r *authRepository) InvalidateEmailOTPs(ctx context.Context, userID, purpose string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.EmailOTP{}).
		Where("user_id = ? AND purpose = ? AND consumed_at IS NULL", userID, purpose).
		Update("consumed_at", now).Error
}

// LatestEmailOTPForUpdate: kode terbaru yang belum terpakai, dikunci supaya dua tebakan bersamaan
// tidak sama-sama lolos dari batas percobaan.
func (r *authRepository) LatestEmailOTPForUpdate(ctx context.Context, userID, purpose string) (*model.EmailOTP, error) {
	var otp model.EmailOTP
	if err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("user_id = ? AND purpose = ? AND consumed_at IS NULL", userID, purpose).
		Order("created_at DESC").
		First(&otp).Error; err != nil {
		return nil, err
	}
	return &otp, nil
}

// CountEmailOTPsSince menghitung semua kode yang DIBUAT sejak since (termasuk yang sudah terpakai),
// untuk batas kirim.
func (r *authRepository) CountEmailOTPsSince(ctx context.Context, userID, purpose string, since time.Time) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.EmailOTP{}).
		Where("user_id = ? AND purpose = ? AND created_at > ?", userID, purpose, since).
		Count(&n).Error
	return n, err
}

func (r *authRepository) IncrementEmailOTPAttempts(ctx context.Context, id string) error {
	return r.db.WithContext(ctx).Model(&model.EmailOTP{}).
		Where("id = ?", id).
		Update("attempts", gorm.Expr("attempts + 1")).Error
}

func (r *authRepository) ConsumeEmailOTP(ctx context.Context, id string, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.EmailOTP{}).
		Where("id = ? AND consumed_at IS NULL", id).
		Update("consumed_at", now).Error
}

func (r *authRepository) DeleteEmailOTPsBefore(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Where("created_at < ?", before).Delete(&model.EmailOTP{})
	return res.RowsAffected, res.Error
}

func (r *authRepository) CreateEmailMessage(ctx context.Context, msg *model.EmailMessage) error {
	return r.db.WithContext(ctx).Create(msg).Error
}
