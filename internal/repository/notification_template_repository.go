package repository

import (
	"app-kita/internal/model"
	"context"

	"gorm.io/gorm"
)

type NotificationTemplateRepository interface {
	FindByKey(ctx context.Context, key, locale string) (*model.NotificationTemplate, error)
	ListByChannel(ctx context.Context, channel, locale string) ([]model.NotificationTemplate, error)
}

type notificationTemplateRepository struct {
	db *gorm.DB
}

func NewNotificationTemplateRepository(db *gorm.DB) NotificationTemplateRepository {
	return &notificationTemplateRepository{db: db}
}

func (r *notificationTemplateRepository) FindByKey(ctx context.Context, key, locale string) (*model.NotificationTemplate, error) {
	var t model.NotificationTemplate
	if err := r.db.WithContext(ctx).First(&t, "key = ? AND locale = ?", key, locale).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *notificationTemplateRepository) ListByChannel(ctx context.Context, channel, locale string) ([]model.NotificationTemplate, error) {
	var rows []model.NotificationTemplate
	err := r.db.WithContext(ctx).
		Where("channel = ? AND locale = ?", channel, locale).
		Order("key").
		Find(&rows).Error
	return rows, err
}
