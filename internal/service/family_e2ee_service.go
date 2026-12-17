package service

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"
)

type callerDeviceCtxKey struct{}

// WithCallerDeviceID menempelkan X-Device-ID pemanggil ke context agar ObservedService &
// ObservedCache bisa mengembalikan wrapped_fdk khusus perangkat Observer tanpa mengubah signature lama.
func WithCallerDeviceID(ctx context.Context, deviceID string) context.Context {
	if deviceID == "" {
		return ctx
	}
	return context.WithValue(ctx, callerDeviceCtxKey{}, deviceID)
}

// CallerDeviceID membaca X-Device-ID dari context (kosong bila tidak diset).
func CallerDeviceID(ctx context.Context) string {
	v, _ := ctx.Value(callerDeviceCtxKey{}).(string)
	return v
}

var (
	ErrDeviceNotRegistered = errors.New("perangkat belum terdaftar; panggil POST /devices terlebih dahulu")
	ErrKeyLevelForbidden   = errors.New("kunci enkripsi detail hanya untuk relasi VIEW_FULL atau MANAGE_LIMITED")
)

type FamilyE2EEService interface {
	RegisterDeviceKeys(ctx context.Context, userID, deviceID string, req model.RegisterDeviceKeysRequest) error
	ListKeyTargets(ctx context.Context, patientID string) ([]model.FamilyKeyTarget, error)
	UploadLinkKey(ctx context.Context, patientID, senderDeviceID, linkID string, req model.UploadLinkKeyRequest) error
}

type familyE2EEService struct {
	repo  repository.FamilyE2EERepository
	links repository.FamilyLinkRepository
	now   func() time.Time
}

func NewFamilyE2EEService(repo repository.FamilyE2EERepository, links repository.FamilyLinkRepository) FamilyE2EEService {
	return &familyE2EEService{
		repo:  repo,
		links: links,
		now:   func() time.Time { return time.Now().UTC() },
	}
}

// DeviceKeySignPayload adalah pesan kanonik yang ditandatangani Ed25519 perangkat untuk mengikat
// kunci publik X25519 ke device_id tertentu (sama persis dengan FamilyCrypto di Android).
func DeviceKeySignPayload(deviceID string, x25519Pub []byte) []byte {
	prefix := "appkita:x25519:v1:" + deviceID + ":"
	out := make([]byte, 0, len(prefix)+len(x25519Pub))
	out = append(out, prefix...)
	out = append(out, x25519Pub...)
	return out
}

func (s *familyE2EEService) RegisterDeviceKeys(
	ctx context.Context, userID, deviceID string, req model.RegisterDeviceKeysRequest,
) error {
	if req.KeyAlgo != model.FamilyKeyAlgoV1 {
		return fmt.Errorf("%w: key_algo tidak didukung (wajib %s)", ErrValidation, model.FamilyKeyAlgoV1)
	}
	if len(req.Ed25519PublicKey) != model.Ed25519PublicKeyBytes {
		return fmt.Errorf("%w: ed25519_public_key harus %d byte", ErrValidation, model.Ed25519PublicKeyBytes)
	}
	if len(req.X25519PublicKey) != model.X25519PublicKeyBytes {
		return fmt.Errorf("%w: x25519_public_key harus %d byte", ErrValidation, model.X25519PublicKeyBytes)
	}
	if len(req.X25519PublicKeySig) != model.Ed25519SignatureBytes {
		return fmt.Errorf("%w: x25519_public_key_sig harus %d byte", ErrValidation, model.Ed25519SignatureBytes)
	}
	if !ed25519.Verify(req.Ed25519PublicKey, DeviceKeySignPayload(deviceID, req.X25519PublicKey), req.X25519PublicKeySig) {
		return fmt.Errorf("%w: tanda tangan x25519_public_key_sig tidak valid", ErrValidation)
	}

	updated, err := s.repo.SaveDeviceKeys(
		ctx, userID, deviceID, req.KeyAlgo,
		req.Ed25519PublicKey, req.X25519PublicKey, req.X25519PublicKeySig,
		s.now(),
	)
	if err != nil {
		return err
	}
	if !updated {
		return ErrDeviceNotRegistered
	}
	cache.InvalidateFamilyPatient(ctx, userID)
	return nil
}

func (s *familyE2EEService) ListKeyTargets(ctx context.Context, patientID string) ([]model.FamilyKeyTarget, error) {
	return s.repo.ListKeyTargetsForPatient(ctx, patientID)
}

func (s *familyE2EEService) UploadLinkKey(
	ctx context.Context, patientID, senderDeviceID, linkID string, req model.UploadLinkKeyRequest,
) error {
	if !isUUID(linkID) {
		return fmt.Errorf("%w: link_id harus UUID", ErrValidation)
	}
	if !isUUID(req.ObserverDeviceID) {
		return fmt.Errorf("%w: observer_device_id harus UUID", ErrValidation)
	}
	if req.KeyVersion < 1 || req.KeyVersion > 1_000_000 {
		return fmt.Errorf("%w: key_version harus >= 1", ErrValidation)
	}
	if len(req.WrappedFDK) < 48 || len(req.WrappedFDK) > 256 {
		return fmt.Errorf("%w: ukuran wrapped_fdk tidak valid (48–256 byte)", ErrValidation)
	}
	if len(req.WrappedFDKSig) != model.Ed25519SignatureBytes {
		return fmt.Errorf("%w: wrapped_fdk_sig harus %d byte", ErrValidation, model.Ed25519SignatureBytes)
	}

	link, err := s.links.FindByID(ctx, linkID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrLinkNotFound
		}
		return err
	}
	if link.PatientID != patientID {
		return ErrLinkNotFound
	}
	if link.Status != model.LinkActive || link.ObserverID == nil {
		return ErrLinkWrongState
	}
	if link.PermissionLevel == model.LevelViewBasic {
		return ErrKeyLevelForbidden
	}

	// Pastikan perangkat pengirim milik Patient dan sudah punya kunci publik Ed25519.
	senderDev, err := s.repo.FindDeviceByUser(ctx, patientID, senderDeviceID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDeviceNotRegistered
		}
		return err
	}
	if len(senderDev.Ed25519PublicKey) != model.Ed25519PublicKeyBytes {
		return fmt.Errorf("%w: perangkat pengirim belum mendaftarkan kunci publik Ed25519", ErrValidation)
	}

	// Pastikan perangkat tujuan benar-benar milik Observer pada link ini (anti-IDOR).
	if _, err := s.repo.FindDeviceByUser(ctx, *link.ObserverID, req.ObserverDeviceID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: observer_device_id tidak ditemukan untuk observer ini", ErrValidation)
		}
		return err
	}

	// Verifikasi tanda tangan Ed25519 Patient atas AAD||wrapped_fdk agar ciphertext rusak ditolak.
	aad := fmt.Sprintf("%s|%s|%d", linkID, req.ObserverDeviceID, req.KeyVersion)
	signed := make([]byte, 0, len(aad)+len(req.WrappedFDK))
	signed = append(signed, aad...)
	signed = append(signed, req.WrappedFDK...)
	if !ed25519.Verify(senderDev.Ed25519PublicKey, signed, req.WrappedFDKSig) {
		return fmt.Errorf("%w: wrapped_fdk_sig tidak cocok dengan kunci Ed25519 perangkat ini", ErrValidation)
	}

	if err := s.repo.UpsertLinkKey(ctx, &model.FamilyLinkKey{
		LinkID:           linkID,
		ObserverDeviceID: req.ObserverDeviceID,
		SenderDeviceID:   senderDeviceID,
		KeyVersion:       req.KeyVersion,
		WrappedFDK:       req.WrappedFDK,
		WrappedFDKSig:    req.WrappedFDKSig,
		CreatedAt:        s.now(),
	}); err != nil {
		return err
	}

	observerID := *link.ObserverID
	cache.InvalidateFamilyPatient(ctx, patientID, observerID)

	if err := s.links.EnqueueOutbox(ctx, &model.NotificationOutbox{
		ID:           newID(),
		TargetUserID: observerID,
		DedupeKey:    fmt.Sprintf("link_key:%s:%s:%d:%s", linkID, req.ObserverDeviceID, req.KeyVersion, newID()),
		Payload: model.NotifPayload{
			Data: map[string]string{
				"type":       "family_key_updated",
				"patient_id": patientID,
				"link_id":    linkID,
				"refresh":    "observed_today",
			},
			TTLSeconds: 300,
		},
	}); err != nil {
		slog.Warn("family_e2ee gagal enqueue silent push", "link_id", linkID, "err", err)
	} else {
		notifier.WakeOutbox()
	}
	return nil
}
