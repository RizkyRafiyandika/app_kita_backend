package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
)

// UserRepository: bacaan data akun untuk fitur di luar auth (Observer, linking, manage). Query
// auth sendiri tetap di AuthRepository karena butuh transaksi dan penguncian khusus.
type UserRepository interface {
	FindByID(ctx context.Context, id string) (*model.User, error)
	// DisplayName mengembalikan nama tampilan user, string kosong kalau tidak diisi.
	DisplayName(ctx context.Context, id string) (string, error)
	// HasManagePin: Patient sudah mengaktifkan PIN Penanggung Jawab (§6.4).
	HasManagePin(ctx context.Context, id string) (bool, error)
	// MarkAlertsRead mencatat waktu terakhir pengguna menandai notifikasi lonceng sudah dibaca.
	MarkAlertsRead(ctx context.Context, id string, at time.Time) error
}

type userRepository struct {
	db *gorm.DB
}

func NewUserRepository(db *gorm.DB) UserRepository {
	return &userRepository{db: db}
}

func (r *userRepository) FindByID(ctx context.Context, id string) (*model.User, error) {
	var u model.User
	if err := r.db.WithContext(ctx).First(&u, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *userRepository) DisplayName(ctx context.Context, id string) (string, error) {
	var u model.User
	if err := r.db.WithContext(ctx).Select("display_name").First(&u, "id = ?", id).Error; err != nil {
		return "", err
	}
	return u.DisplayName, nil
}

func (r *userRepository) HasManagePin(ctx context.Context, id string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.User{}).
		Where("id = ? AND manage_pin_hash IS NOT NULL", id).
		Count(&n).Error
	return n > 0, err
}

func (r *userRepository) MarkAlertsRead(ctx context.Context, id string, at time.Time) error {
	return r.db.WithContext(ctx).Model(&model.User{}).
		Where("id = ?", id).
		Update("alerts_read_at", at).Error
}
