package service

import (
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrDeviceNotFound = errors.New("device tidak ditemukan")
	ErrDeviceNoToken  = errors.New("device belum punya token FCM")
)

type NotificationService interface {
	SendToToken(ctx context.Context, targetToken string, msg notifier.Message) error
	SendToDevice(ctx context.Context, userID, deviceID string, msg notifier.Message) error
}

type notificationService struct {
	notifier notifier.Notifier
	devices  repository.DeviceRepository
}

func NewNotificationService(n notifier.Notifier, devices repository.DeviceRepository) NotificationService {
	return &notificationService{notifier: n, devices: devices}
}

func (s *notificationService) SendToToken(ctx context.Context, targetToken string, msg notifier.Message) error {
	if targetToken == "" {
		return fmt.Errorf("%w: token tujuan tidak boleh kosong", ErrValidation)
	}

	err := s.notifier.Send(ctx, targetToken, msg)
	if errors.Is(err, notifier.ErrTokenGone) {
		// Token mati: lepas dari device mana pun supaya tidak dicoba terus.
		if clearErr := s.devices.ClearToken(ctx, targetToken); clearErr != nil {
			return errors.Join(err, clearErr)
		}
	}
	return err
}

// SendToDevice hanya mengirim ke device milik userID. Device milik orang lain dilaporkan
// "tidak ditemukan", bukan "dilarang", supaya keberadaannya tidak bocor.
func (s *notificationService) SendToDevice(ctx context.Context, userID, deviceID string, msg notifier.Message) error {
	if _, err := uuid.Parse(deviceID); err != nil {
		return fmt.Errorf("%w: id device harus UUID", ErrValidation)
	}

	device, err := s.devices.FindByID(ctx, deviceID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && device.UserID != userID) {
		return ErrDeviceNotFound
	}
	if err != nil {
		return err
	}

	if device.FCMToken == nil {
		return ErrDeviceNoToken
	}
	return s.SendToToken(ctx, *device.FCMToken, msg)
}
