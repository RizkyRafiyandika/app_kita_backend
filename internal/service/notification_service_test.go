package service

import (
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

type fakeNotifier struct {
	err    error
	sentTo []string
}

func (f *fakeNotifier) Send(_ context.Context, token string, _ notifier.Message) error {
	f.sentTo = append(f.sentTo, token)
	return f.err
}

type fakeDeviceRepo struct {
	devices  map[string]*model.Device
	upserted *model.Device
	cleared  []string
}

func (f *fakeDeviceRepo) Upsert(_ context.Context, d *model.Device) error {
	f.upserted = d
	if f.devices == nil {
		f.devices = map[string]*model.Device{}
	}
	if existing, ok := f.devices[d.ID]; ok {
		d.IsActive = existing.IsActive // meniru upsert yang tidak menyentuh is_active
	}
	f.devices[d.ID] = d
	return nil
}

func (f *fakeDeviceRepo) FindByID(_ context.Context, id string) (*model.Device, error) {
	if d, ok := f.devices[id]; ok {
		return d, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeDeviceRepo) ClearToken(_ context.Context, token string) error {
	f.cleared = append(f.cleared, token)
	return nil
}

func (f *fakeDeviceRepo) FindActiveByUser(_ context.Context, userID string) (*model.Device, error) {
	for _, d := range f.devices {
		if d.UserID == userID && d.IsActive && d.FCMToken != nil {
			return d, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeDeviceRepo) FindLatestActive(_ context.Context, userID string) (*model.Device, error) {
	for _, d := range f.devices {
		if d.UserID == userID && d.IsActive {
			return d, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeDeviceRepo) FindStaleDevices(_ context.Context, _ time.Time) ([]model.Device, error) {
	return nil, nil
}

func strPtr(s string) *string { return &s }

const (
	testUserID   = "0192b3c4-0000-7000-8000-000000000001"
	testDeviceID = "0192b3c4-d5e6-7f80-9a1b-2c3d4e5f6a7b"
)

// ownedDevice: device testDeviceID milik testUserID dengan token FCM "tok".
func ownedDevice() map[string]*model.Device {
	return map[string]*model.Device{testDeviceID: {ID: testDeviceID, UserID: testUserID, FCMToken: strPtr("tok")}}
}

func TestSendToDevice_Success(t *testing.T) {
	n := &fakeNotifier{}
	repo := &fakeDeviceRepo{devices: ownedDevice()}

	if err := NewNotificationService(n, repo).SendToDevice(context.Background(), testUserID, testDeviceID, notifier.Message{}); err != nil {
		t.Fatalf("err = %v, mau nil", err)
	}
	if len(n.sentTo) != 1 || n.sentTo[0] != "tok" {
		t.Fatalf("sentTo = %v, mau [tok]", n.sentTo)
	}
	if len(repo.cleared) != 0 {
		t.Fatalf("token tidak boleh dihapus saat sukses, cleared = %v", repo.cleared)
	}
}

func TestSendToDevice_TokenGoneClearsToken(t *testing.T) {
	n := &fakeNotifier{err: notifier.ErrTokenGone}
	repo := &fakeDeviceRepo{devices: ownedDevice()}

	err := NewNotificationService(n, repo).SendToDevice(context.Background(), testUserID, testDeviceID, notifier.Message{})
	if !errors.Is(err, notifier.ErrTokenGone) {
		t.Fatalf("err = %v, mau ErrTokenGone", err)
	}
	if len(repo.cleared) != 1 || repo.cleared[0] != "tok" {
		t.Fatalf("cleared = %v, mau [tok]", repo.cleared)
	}
}

func TestSendToDevice_InvalidArgumentKeepsToken(t *testing.T) {
	n := &fakeNotifier{err: notifier.ErrInvalidArgument}
	repo := &fakeDeviceRepo{devices: ownedDevice()}

	err := NewNotificationService(n, repo).SendToDevice(context.Background(), testUserID, testDeviceID, notifier.Message{})
	if !errors.Is(err, notifier.ErrInvalidArgument) {
		t.Fatalf("err = %v, mau ErrInvalidArgument", err)
	}
	if len(repo.cleared) != 0 {
		t.Fatalf("token tidak boleh dihapus, cleared = %v", repo.cleared)
	}
}

func TestSendToDevice_NotFound(t *testing.T) {
	n := &fakeNotifier{}
	err := NewNotificationService(n, &fakeDeviceRepo{}).SendToDevice(context.Background(), testUserID, "0192b3c4-ffff-7fff-8fff-ffffffffffff", notifier.Message{})
	if !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("err = %v, mau ErrDeviceNotFound", err)
	}
	if len(n.sentTo) != 0 {
		t.Fatal("notifier tidak boleh dipanggil")
	}
}

func TestSendToDevice_NoToken(t *testing.T) {
	n := &fakeNotifier{}
	repo := &fakeDeviceRepo{devices: map[string]*model.Device{testDeviceID: {ID: testDeviceID, UserID: testUserID}}}

	err := NewNotificationService(n, repo).SendToDevice(context.Background(), testUserID, testDeviceID, notifier.Message{})
	if !errors.Is(err, ErrDeviceNoToken) {
		t.Fatalf("err = %v, mau ErrDeviceNoToken", err)
	}
	if len(n.sentTo) != 0 {
		t.Fatal("notifier tidak boleh dipanggil")
	}
}

func TestSendToToken_Empty(t *testing.T) {
	err := NewNotificationService(&fakeNotifier{}, &fakeDeviceRepo{}).SendToToken(context.Background(), "", notifier.Message{})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v, mau ErrValidation", err)
	}
}

func TestSendToDevice_OtherUsersDeviceIsNotFound(t *testing.T) {
	n := &fakeNotifier{}
	repo := &fakeDeviceRepo{devices: ownedDevice()}

	err := NewNotificationService(n, repo).SendToDevice(context.Background(), "0192b3c4-0000-7000-8000-000000000999", testDeviceID, notifier.Message{})
	if !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("err = %v, mau ErrDeviceNotFound", err)
	}
	if len(n.sentTo) != 0 {
		t.Fatal("tidak boleh mengirim ke device milik user lain")
	}
}

func TestSendToDevice_InvalidID(t *testing.T) {
	err := NewNotificationService(&fakeNotifier{}, &fakeDeviceRepo{}).SendToDevice(context.Background(), testUserID, "bukan-uuid", notifier.Message{})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v, mau ErrValidation", err)
	}
}

func TestRegisterDevice(t *testing.T) {
	repo := &fakeDeviceRepo{}

	d, err := NewDeviceService(repo).Register(context.Background(), testUserID, testDeviceID, &model.RegisterDeviceRequest{FCMToken: "  "})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if d.ID != testDeviceID || d.UserID != testUserID {
		t.Errorf("device = %s milik %s, mau %s milik %s", d.ID, d.UserID, testDeviceID, testUserID)
	}
	if d.FCMToken != nil {
		t.Errorf("token kosong harus jadi NULL, dapat %q", *d.FCMToken)
	}
	if d.AppVersion != "0.0.0" {
		t.Errorf("default salah: app_version=%q", d.AppVersion)
	}
}

func TestRegisterDevice_Capabilities(t *testing.T) {
	repo := &fakeDeviceRepo{}
	svc := NewDeviceService(repo)

	d, err := svc.Register(context.Background(), testUserID, testDeviceID, &model.RegisterDeviceRequest{
		Capabilities: []string{"delivery_state", "delivery_state", "canary"},
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(d.Capabilities) != 2 || !d.Capabilities.Contains(model.CapabilityDeliveryState) {
		t.Fatalf("capabilities harus dedupe: %v", d.Capabilities)
	}

	for _, bad := range []string{"Delivery", "a,b", "", "{x}"} {
		_, err := svc.Register(context.Background(), testUserID, testDeviceID, &model.RegisterDeviceRequest{Capabilities: []string{bad}})
		if !errors.Is(err, ErrValidation) {
			t.Fatalf("capability %q harus ditolak, dapat %v", bad, err)
		}
	}
}
