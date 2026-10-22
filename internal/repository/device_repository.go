package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type DeviceRepository interface {
	Upsert(ctx context.Context, data *model.Device) error
	FindByID(ctx context.Context, id string) (*model.Device, error)
	FindActiveByUser(ctx context.Context, userID string) (*model.Device, error)
	// FindLatestActive: device aktif user dengan last_seen_at terbaru, dengan atau tanpa token
	// FCM. Dipakai layar Observer untuk keadaan kontak (§9.4).
	FindLatestActive(ctx context.Context, userID string) (*model.Device, error)
	FindStaleDevices(ctx context.Context, cutoff time.Time) ([]model.Device, error)
	ClearToken(ctx context.Context, token string) error
}

type deviceRepository struct {
	db *gorm.DB
}

func NewDeviceRepository(db *gorm.DB) DeviceRepository {
	return &deviceRepository{db: db}
}

func (r *deviceRepository) Upsert(ctx context.Context, data *model.Device) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Token yang sama bisa pindah ke device ID baru (mis. data app dihapus lalu
		// daftar ulang). Lepas dari pemilik lamanya dulu supaya idx_device_token tidak bentrok.
		if data.FCMToken != nil {
			if err := tx.Model(&model.Device{}).
				Where("fcm_token = ? AND id <> ?", *data.FCMToken, data.ID).
				Update("fcm_token", nil).Error; err != nil {
				return err
			}
		}

		// is_active sengaja tidak di-update: status aktif hanya diatur login dan
		// "Pindahkan pengingat ke HP ini" (satu perangkat aktif per akun, §12.4).
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"user_id", "fcm_token", "app_version", "notif_enabled",
				"exact_alarm_allowed", "capabilities", "last_seen_at",
			}),
		}).Create(data).Error
	})
}

func (r *deviceRepository) FindByID(ctx context.Context, id string) (*model.Device, error) {
	var data model.Device
	if err := r.db.WithContext(ctx).First(&data, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &data, nil
}

func (r *deviceRepository) FindActiveByUser(ctx context.Context, userID string) (*model.Device, error) {
	var data model.Device
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND is_active = true AND fcm_token IS NOT NULL", userID).
		Order("last_seen_at DESC").
		First(&data).Error
	if err != nil {
		return nil, err
	}
	return &data, nil
}

func (r *deviceRepository) FindLatestActive(ctx context.Context, userID string) (*model.Device, error) {
	var data model.Device
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND is_active = true", userID).
		Order("last_seen_at DESC").
		First(&data).Error
	if err != nil {
		return nil, err
	}
	return &data, nil
}

func (r *deviceRepository) FindStaleDevices(ctx context.Context, cutoff time.Time) ([]model.Device, error) {
	var devices []model.Device
	err := r.db.WithContext(ctx).
		Where("is_active = true AND last_seen_at < ?", cutoff).
		Where("user_id IN (?)",
			r.db.Model(&model.FamilyLink{}).
				Select("patient_id").
				Where("status = ?", model.LinkActive),
		).
		Find(&devices).Error
	return devices, err
}

func (r *deviceRepository) ClearToken(ctx context.Context, token string) error {
	return r.db.WithContext(ctx).Model(&model.Device{}).
		Where("fcm_token = ?", token).
		Update("fcm_token", nil).Error
}
