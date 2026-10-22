package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"strings"
	"time"
)

type DeviceService interface {
	Register(ctx context.Context, userID, deviceID string, req *model.RegisterDeviceRequest) (*model.Device, error)
}

type deviceService struct {
	repo repository.DeviceRepository
}

func NewDeviceService(repo repository.DeviceRepository) DeviceService {
	return &deviceService{repo: repo}
}

// Register memperbarui data device milik sesi yang sedang login. userID dan deviceID berasal
// dari sesi, bukan dari body, supaya klien tidak bisa mendaftarkan device ke akun orang lain.
func (s *deviceService) Register(ctx context.Context, userID, deviceID string, req *model.RegisterDeviceRequest) (*model.Device, error) {
	data := model.Device{
		ID:                deviceID,
		UserID:            userID,
		AppVersion:        appVersionOrDefault(req.AppVersion),
		NotifEnabled:      req.NotifEnabled,
		ExactAlarmAllowed: req.ExactAlarmAllowed,
		LastSeenAt:        time.Now().UTC(),
	}
	// Token kosong = device terdaftar tapi belum bisa menerima push (mis. izin notifikasi ditolak).
	if token := strings.TrimSpace(req.FCMToken); token != "" {
		data.FCMToken = &token
	}

	if err := s.repo.Upsert(ctx, &data); err != nil {
		return nil, err
	}
	// Baca ulang supaya is_active di respons adalah nilai sebenarnya, bukan nilai body.
	return s.repo.FindByID(ctx, deviceID)
}

func appVersionOrDefault(v string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return "0.0.0"
}
