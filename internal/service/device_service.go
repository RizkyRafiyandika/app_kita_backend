package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const maxCapabilities = 32

// Nama capability sengaja sempit: huruf kecil, angka, garis bawah. Selain menjaga data tetap rapi,
// ini juga syarat model.StringArray (tanpa koma/kutip/kurung).
var capabilityPattern = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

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
	caps, err := normalizeCapabilities(req.Capabilities)
	if err != nil {
		return nil, err
	}
	data := model.Device{
		ID:                deviceID,
		UserID:            userID,
		AppVersion:        appVersionOrDefault(req.AppVersion),
		NotifEnabled:      req.NotifEnabled,
		ExactAlarmAllowed: req.ExactAlarmAllowed,
		Capabilities:      caps,
		LastSeenAt:        time.Now().UTC(),
	}
	if req.DeviceName != nil {
		if name := truncateRunes(strings.TrimSpace(*req.DeviceName), model.MaxDeviceNameRunes); name != "" {
			data.DeviceName = &name
		}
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

// normalizeCapabilities: validasi format, buang duplikat. Daftar kosong sah (app versi lama).
func normalizeCapabilities(in []string) (model.StringArray, error) {
	if len(in) > maxCapabilities {
		return nil, fmt.Errorf("%w: capabilities maksimal %d", ErrValidation, maxCapabilities)
	}
	out := model.StringArray{}
	seen := map[string]bool{}
	for _, c := range in {
		if !capabilityPattern.MatchString(c) {
			return nil, fmt.Errorf("%w: capability %q harus huruf kecil, angka, atau _ (maks. 32)", ErrValidation, c)
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// truncateRunes memotong ke maksimal n karakter (bukan byte), aman untuk huruf non-ASCII.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func appVersionOrDefault(v string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return "0.0.0"
}
