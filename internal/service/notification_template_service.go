package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"fmt"
)

// NotificationTemplateService membagikan template notifikasi ke app. Yang dipakai app: channel
// local (pengingat dosis & stok yang dirender di HP Patient), supaya teksnya bisa diubah dari DB
// tanpa rilis app.
type NotificationTemplateService interface {
	List(ctx context.Context, channel string) ([]model.NotificationTemplateItem, error)
}

type notificationTemplateService struct {
	repo repository.NotificationTemplateRepository
}

func NewNotificationTemplateService(repo repository.NotificationTemplateRepository) NotificationTemplateService {
	return &notificationTemplateService{repo: repo}
}

func (s *notificationTemplateService) List(ctx context.Context, channel string) ([]model.NotificationTemplateItem, error) {
	if channel != model.TemplateChannelPush && channel != model.TemplateChannelLocal {
		return nil, fmt.Errorf("%w: channel harus push atau local", ErrValidation)
	}
	rows, err := s.repo.ListByChannel(ctx, channel, model.TemplateLocaleDefault)
	if err != nil {
		return nil, err
	}
	items := make([]model.NotificationTemplateItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.NotificationTemplateItem{
			Key: r.Key, Title: r.Title, Body: r.Body, UpdatedAt: r.UpdatedAt.UTC(),
		})
	}
	return items, nil
}
