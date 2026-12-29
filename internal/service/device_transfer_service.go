package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/cache"
	"app-kita/internal/config"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
)

var (
	// ErrTransferRequired: akun ini aktif di HP lain; pindah wajib lewat POST /devices/transfer.
	ErrTransferRequired = errors.New("akun ini aktif di HP lain, minta pindah lewat persetujuan HP lama")
	// ErrAlreadyActive: HP ini sudah menjadi HP aktif, tidak ada yang perlu dipindahkan.
	ErrAlreadyActive = errors.New("HP ini sudah menjadi perangkat aktif")
	// ErrTransferNotFound: transfer tidak ada, atau bukan milik HP ini (HP asal / tujuan).
	ErrTransferNotFound = errors.New("permintaan pindah tidak ditemukan")
	// ErrTransferNotPending: transfer sudah selesai / ditolak / dibatalkan.
	ErrTransferNotPending = errors.New("permintaan pindah sudah tidak menunggu jawaban")
	// ErrPackageTooLarge: data terkunci dari HP lama melebihi maxTransferPackage.
	ErrPackageTooLarge = errors.New("data yang dipindahkan terlalu besar")
	// ErrPackageNotFound: tidak ada data terkunci untuk diambil (disetujui otomatis tanpa HP
	// lama, sudah diambil & dikonfirmasi, atau sudah dihapus janitor).
	ErrPackageNotFound = errors.New("tidak ada data obat yang menunggu dipindahkan")
)

const (
	// defaultTransferAutoApprove: tanpa jawaban dari HP lama, pindah disetujui otomatis setelah
	// ini. Jalan keluar kalau HP lama hilang / rusak; selama menunggu, HP lama tetap bisa menolak.
	defaultTransferAutoApprove = 24 * time.Hour
	// unknownDeviceName: dipakai di teks notifikasi kalau app belum mengirim device_name.
	unknownDeviceName = "HP lain"
	autoApproveBatch  = 100

	// Kunci publik HP tujuan (setelah base64 didekode). P-256 SubjectPublicKeyInfo = 91 byte,
	// X25519 mentah = 32 byte; batas atas longgar tapi cukup kecil untuk tidak disalahgunakan.
	minPublicKeyBytes = 32
	maxPublicKeyBytes = 200
	// maxTransferPackage: ekspor obat + jadwal + riwayat setahun (terkompresi) jauh di bawah ini.
	// 2 MiB biner ≈ 2,8 MB base64, masih di bawah BodyLimit Fiber 4 MB.
	maxTransferPackage = 2 << 20
	// transferPackageRetention: titipan yang tidak pernah diambil HP tujuan dihapus janitor.
	transferPackageRetention = 7 * 24 * time.Hour
	// resolvedTransferRetention: riwayat device_transfers selesai/ditolak/batal dihapus setelah 30 hari.
	resolvedTransferRetention = 30 * 24 * time.Hour

	// Amplop paket dari app (TransferCrypto.seal): "AKT2" | panjang kunci pengirim (uint16 big-
	// endian) | kunci publik pengirim | IV 12 byte | ciphertext + tag GCM 16 byte. AKT2 = kunci ikut
	// dicampur PSK dari QR yang tidak pernah lewat server. AKT1 (tanpa PSK) sengaja ditolak: belum
	// pernah dirilis, dan menerimanya membuka jalan bagi paket palsu. Format baru di app wajib
	// ditambahkan di sini dulu sebelum app-nya dirilis.
	packageMagic    = "AKT2"
	packageIVBytes  = 12
	packageTagBytes = 16
)

type DeviceTransferConfig struct {
	AutoApproveAfter time.Duration
	Now              func() time.Time
}

// DeviceTransferService: satu akun hanya boleh dipakai di satu HP (§12.4). HP baru tidak bisa
// mengambil alih diam-diam; ia meminta pindah, HP lama yang menyetujui (atau otomatis setelah
// AutoApproveAfter). Selesai = HP baru aktif, HP lama nonaktif + sesinya dicabut (moved) + diberi
// tahu lewat push. Lihat auth.md §1.11.
type DeviceTransferService interface {
	// Request dipanggil HP BARU. created=false: permintaan yang sama sudah ada (idempoten).
	// publicKey (base64, boleh kosong): kunci publik sekali pakai HP baru, untuk data yang ikut pindah.
	Request(ctx context.Context, p authn.Principal, publicKey string) (view *model.TransferView, created bool, err error)
	Get(ctx context.Context, p authn.Principal, id string) (*model.TransferView, error)
	// Incoming: permintaan yang menunggu jawaban HP INI (HP lama). nil = tidak ada.
	Incoming(ctx context.Context, p authn.Principal) (*model.TransferView, error)
	// Approve dipanggil HP LAMA. pkg (base64, boleh kosong): data obatnya yang sudah dikunci dengan
	// kunci publik HP baru; disimpan dalam transaksi yang sama dengan persetujuan.
	Approve(ctx context.Context, p authn.Principal, id, pkg string) (*model.TransferView, error)
	Reject(ctx context.Context, p authn.Principal, id string) (*model.TransferView, error)
	Cancel(ctx context.Context, p authn.Principal, id string) (*model.TransferView, error)
	// AutoApproveDue: dijalankan janitor; menyelesaikan permintaan yang lewat auto_approve_at.
	AutoApproveDue(ctx context.Context) (int, error)

	// Package: data terkunci untuk HP TUJUAN dari transfer yang sudah selesai. Server tidak bisa
	// membukanya. Tetap tersimpan sampai AckPackage, supaya respons yang hilang di jalan bisa diulang.
	Package(ctx context.Context, p authn.Principal, id string) ([]byte, error)
	// AckPackage: HP tujuan selesai mengimpor; titipan dihapus. Idempoten.
	AckPackage(ctx context.Context, p authn.Principal, id string) error
	// PurgeExpiredPackages: dijalankan janitor; hapus titipan lebih tua dari 7 hari.
	PurgeExpiredPackages(ctx context.Context) (int, error)
	// PurgeResolvedTransfers: dijalankan janitor; hapus riwayat transfer selesai > 30 hari.
	PurgeResolvedTransfers(ctx context.Context) (int, error)
}

type deviceTransferService struct {
	repo repository.AuthRepository
	cfg  DeviceTransferConfig
}

func NewDeviceTransferService(repo repository.AuthRepository, cfg DeviceTransferConfig) DeviceTransferService {
	if cfg.AutoApproveAfter <= 0 {
		cfg.AutoApproveAfter = config.ActiveMonitoringPolicy().TransferAutoApproveAfter
		if cfg.AutoApproveAfter <= 0 {
			cfg.AutoApproveAfter = defaultTransferAutoApprove
		}
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &deviceTransferService{repo: repo, cfg: cfg}
}

func (s *deviceTransferService) Request(ctx context.Context, p authn.Principal, publicKey string) (*model.TransferView, bool, error) {
	key, err := normalizePublicKey(publicKey)
	if err != nil {
		return nil, false, err
	}
	now := s.cfg.Now()
	var (
		result  *model.DeviceTransfer
		created bool
	)
	err = s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		self, err := tx.FindDeviceByID(ctx, p.DeviceID)
		if err != nil {
			return err
		}
		if self.UserID != p.UserID {
			return authn.ErrTokenInvalid
		}
		if self.IsActive {
			return ErrAlreadyActive
		}

		others, err := tx.OtherActiveDevices(ctx, p.UserID, p.DeviceID)
		if err != nil {
			return err
		}
		if len(others) == 0 {
			// Tidak ada HP aktif yang perlu dimintai izin: langsung aktif. Dicatat juga sebagai
			// transfer (from = to) supaya riwayat pindah HP lengkap.
			if err := tx.SetDeviceActive(ctx, p.DeviceID); err != nil {
				return err
			}
			result = &model.DeviceTransfer{
				ID: newID(), UserID: p.UserID, FromDeviceID: p.DeviceID, ToDeviceID: p.DeviceID,
				Status: model.TransferCompleted, AutoApproveAt: now, CreatedAt: now, ResolvedAt: &now,
			}
			created = true
			return tx.CreateTransfer(ctx, result)
		}

		pending, err := tx.FindPendingTransferForUpdate(ctx, p.UserID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if pending != nil {
			if pending.ToDeviceID == p.DeviceID {
				result = pending // idempoten: tombol ditekan dua kali / app dibuka ulang
				// HP baru bisa kehilangan kunci privatnya (app dipasang ulang) lalu meminta lagi
				// dengan kunci baru: data harus dikunci untuk kunci yang masih dipegangnya.
				if key != nil && (pending.RecipientPublicKey == nil || *pending.RecipientPublicKey != *key) {
					if err := tx.SetTransferPublicKey(ctx, pending.ID, *key); err != nil {
						return err
					}
					pending.RecipientPublicKey = key
				}
				return nil
			}
			// Permintaan lama dari HP lain lagi: yang terbaru menggantikannya.
			if err := tx.ResolveTransfer(ctx, pending.ID, model.TransferCancelled, now); err != nil {
				return err
			}
		}

		from, err := latestDevice(ctx, tx, others)
		if err != nil {
			return err
		}
		result = &model.DeviceTransfer{
			ID: newID(), UserID: p.UserID, FromDeviceID: from.ID, ToDeviceID: p.DeviceID,
			Status: model.TransferPending, AutoApproveAt: now.Add(s.cfg.AutoApproveAfter), CreatedAt: now,
			RecipientPublicKey: key,
		}
		created = true
		if err := tx.CreateTransfer(ctx, result); err != nil {
			return err
		}

		msg := notifier.Render(ctx, model.TplDeviceTransferRequest, notifier.Vars{
			"to_device_name": self.DeviceNameOr(unknownDeviceName),
		})
		fromID := from.ID
		return tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
			ID:             newID(),
			TargetUserID:   p.UserID,
			TargetDeviceID: &fromID,
			DedupeKey:      "device_transfer_request:" + result.ID,
			Payload: model.NotifPayload{
				Title: msg.Title,
				Body:  msg.Body,
				Data: map[string]string{
					"type":                  model.NotifDeviceTransferRequest,
					"transfer_id":           result.ID,
					notifier.DataKeyChannel: model.AndroidChannelFamilyAlert,
					notifier.DataKeyRoute:   notifier.RouteDeviceTransfer,
				},
				// Lewat batas otomatis, permintaannya sudah selesai sendiri; jangan kirim basi.
				TTLSeconds: int(s.cfg.AutoApproveAfter / time.Second),
			},
		})
	})
	if err != nil {
		return nil, false, err
	}
	view, err := s.view(ctx, s.repo, result)
	return view, created, err
}

func (s *deviceTransferService) Get(ctx context.Context, p authn.Principal, id string) (*model.TransferView, error) {
	return s.act(ctx, p, id, func(t *model.DeviceTransfer) bool { return t.FromDeviceID == p.DeviceID || t.ToDeviceID == p.DeviceID }, nil)
}

func (s *deviceTransferService) Incoming(ctx context.Context, p authn.Principal) (*model.TransferView, error) {
	now := s.cfg.Now()
	var result *model.DeviceTransfer
	err := s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		t, err := tx.FindPendingIncomingForUpdate(ctx, p.DeviceID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if t.UserID != p.UserID {
			return nil
		}
		if !now.Before(t.AutoApproveAt) {
			// Batas waktu lewat tanpa jawaban: selesaikan sekarang. Status completed dikembalikan
			// supaya app HP lama langsung tahu dirinya sudah dipindahkan.
			if err := s.complete(ctx, tx, t, now, false); err != nil {
				return err
			}
		}
		result = t
		return nil
	})
	if err != nil || result == nil {
		return nil, err
	}
	return s.view(ctx, s.repo, result)
}

func (s *deviceTransferService) Approve(ctx context.Context, p authn.Principal, id, pkg string) (*model.TransferView, error) {
	payload, err := decodePackage(pkg)
	if err != nil {
		return nil, err
	}
	return s.act(ctx, p, id,
		func(t *model.DeviceTransfer) bool { return t.FromDeviceID == p.DeviceID },
		func(ctx context.Context, tx repository.AuthRepository, t *model.DeviceTransfer, now time.Time) error {
			if err := s.complete(ctx, tx, t, now, payload != nil); err != nil {
				return err
			}
			if payload == nil {
				return nil
			}
			return tx.SaveTransferPackage(ctx, t.ID, payload, now)
		})
}

func (s *deviceTransferService) Package(ctx context.Context, p authn.Principal, id string) ([]byte, error) {
	t, err := s.ownTarget(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if t.Status != model.TransferCompleted {
		return nil, ErrPackageNotFound
	}
	payload, err := s.repo.FindTransferPackage(ctx, t.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrPackageNotFound
	}
	return payload, err
}

func (s *deviceTransferService) AckPackage(ctx context.Context, p authn.Principal, id string) error {
	t, err := s.ownTarget(ctx, p, id)
	if err != nil {
		return err
	}
	return s.repo.DeleteTransferPackage(ctx, t.ID)
}

func (s *deviceTransferService) PurgeExpiredPackages(ctx context.Context) (int, error) {
	n, err := s.repo.DeleteTransferPackagesBefore(ctx, s.cfg.Now().Add(-transferPackageRetention))
	return int(n), err
}

func (s *deviceTransferService) PurgeResolvedTransfers(ctx context.Context) (int, error) {
	n, err := s.repo.DeleteResolvedTransfersBefore(ctx, s.cfg.Now().Add(-resolvedTransferRetention))
	return int(n), err
}

// ownTarget: transfer milik akun ini yang tujuannya HP ini. Data terkunci hanya untuk HP tujuan;
// HP lain (termasuk HP asal) mendapat 404 seperti aksi transfer lainnya.
func (s *deviceTransferService) ownTarget(ctx context.Context, p authn.Principal, id string) (*model.DeviceTransfer, error) {
	if _, err := parseDeviceID(id); err != nil {
		return nil, ErrTransferNotFound
	}
	var result *model.DeviceTransfer
	err := s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		t, err := tx.FindTransferForUpdate(ctx, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTransferNotFound
		}
		if err != nil {
			return err
		}
		if t.UserID != p.UserID || t.ToDeviceID != p.DeviceID {
			return ErrTransferNotFound
		}
		result = t
		return nil
	})
	return result, err
}

// normalizePublicKey: nil kalau tidak dikirim (app versi lama / tanpa data yang ikut pindah).
func normalizePublicKey(raw string) (*string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return nil, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return nil, fmt.Errorf("%w: public_key harus base64", ErrValidation)
	}
	if len(decoded) < minPublicKeyBytes || len(decoded) > maxPublicKeyBytes {
		return nil, fmt.Errorf("%w: public_key harus %d-%d byte", ErrValidation, minPublicKeyBytes, maxPublicKeyBytes)
	}
	return &key, nil
}

// decodePackage: nil kalau tidak dikirim (Izinkan tanpa data, mis. app versi lama).
func decodePackage(raw string) ([]byte, error) {
	if raw == "" {
		return nil, nil
	}
	// Ukur dari panjang base64 dulu supaya kiriman raksasa tidak sempat didekode.
	if base64.StdEncoding.DecodedLen(len(raw)) > maxTransferPackage+3 {
		return nil, ErrPackageTooLarge
	}
	payload, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: package harus base64", ErrValidation)
	}
	if len(payload) == 0 {
		return nil, nil
	}
	if len(payload) > maxTransferPackage {
		return nil, ErrPackageTooLarge
	}
	if err := checkPackageEnvelope(payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func checkPackageEnvelope(payload []byte) error {
	header := len(packageMagic) + 2
	if len(payload) < header || !bytes.HasPrefix(payload, []byte(packageMagic)) {
		return fmt.Errorf("%w: package bukan paket pindah HP", ErrValidation)
	}
	keyLen := int(binary.BigEndian.Uint16(payload[len(packageMagic):header]))
	if keyLen < minPublicKeyBytes || keyLen > maxPublicKeyBytes {
		return fmt.Errorf("%w: kunci pengirim di package harus %d-%d byte", ErrValidation, minPublicKeyBytes, maxPublicKeyBytes)
	}
	if len(payload) < header+keyLen+packageIVBytes+packageTagBytes {
		return fmt.Errorf("%w: package terpotong", ErrValidation)
	}
	return nil
}

func (s *deviceTransferService) Reject(ctx context.Context, p authn.Principal, id string) (*model.TransferView, error) {
	return s.act(ctx, p, id,
		func(t *model.DeviceTransfer) bool { return t.FromDeviceID == p.DeviceID },
		s.resolveTo(model.TransferRejected))
}

func (s *deviceTransferService) Cancel(ctx context.Context, p authn.Principal, id string) (*model.TransferView, error) {
	return s.act(ctx, p, id,
		func(t *model.DeviceTransfer) bool { return t.ToDeviceID == p.DeviceID },
		s.resolveTo(model.TransferCancelled))
}

func (s *deviceTransferService) resolveTo(status string) func(context.Context, repository.AuthRepository, *model.DeviceTransfer, time.Time) error {
	return func(ctx context.Context, tx repository.AuthRepository, t *model.DeviceTransfer, now time.Time) error {
		t.Status, t.ResolvedAt = status, &now
		return tx.ResolveTransfer(ctx, t.ID, status, now)
	}
}

func (s *deviceTransferService) act(
	ctx context.Context,
	p authn.Principal,
	id string,
	allowed func(*model.DeviceTransfer) bool,
	action func(context.Context, repository.AuthRepository, *model.DeviceTransfer, time.Time) error,
) (*model.TransferView, error) {
	if _, err := parseDeviceID(id); err != nil {
		return nil, ErrTransferNotFound
	}
	now := s.cfg.Now()
	var result *model.DeviceTransfer
	err := s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
		t, err := tx.FindTransferForUpdate(ctx, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTransferNotFound
		}
		if err != nil {
			return err
		}
		if t.UserID != p.UserID || !allowed(t) {
			return ErrTransferNotFound
		}
		result = t

		if t.Status == model.TransferPending && !now.Before(t.AutoApproveAt) {
			if err := s.complete(ctx, tx, t, now, false); err != nil {
				return err
			}
		}
		if action == nil {
			return nil
		}
		if t.Status != model.TransferPending {
			return ErrTransferNotPending
		}
		return action(ctx, tx, t, now)
	})
	if err != nil {
		return nil, err
	}
	return s.view(ctx, s.repo, result)
}

func (s *deviceTransferService) AutoApproveDue(ctx context.Context) (int, error) {
	now := s.cfg.Now()
	ids, err := s.repo.DueTransferIDs(ctx, now, autoApproveBatch)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, id := range ids {
		err := s.repo.Transaction(ctx, func(tx repository.AuthRepository) error {
			t, err := tx.FindTransferForUpdate(ctx, id)
			if err != nil {
				return err
			}
			// Dicek ulang di bawah kunci: mungkin baru saja disetujui / ditolak.
			if t.Status != model.TransferPending || now.Before(t.AutoApproveAt) {
				return nil
			}
			done++
			return s.complete(ctx, tx, t, now, false)
		})
		if err != nil {
			slog.ErrorContext(ctx, "transfer: persetujuan otomatis gagal", "transfer_id", id, "err", err)
		}
	}
	return done, nil
}

// complete menjalankan pindah HP dalam transaksi pemanggil: HP tujuan aktif, semua HP aktif lain
// (normalnya hanya HP asal) dinonaktifkan dan sesinya dicabut dengan alasan "moved", lalu masing-
// masing diberi satu push "akunmu dipindahkan". Jika pindah selesai TANPA paket data (`hasPackage=false`,
// mis. HP lama rusak/hilang via kode email atau auto-approve 24 jam), rencana obat & kontrol lama
// langsung dibersihkan dan Observer aktif diberi 1 kabar tenang agar tidak muncul jadwal hantu.
func (s *deviceTransferService) complete(ctx context.Context, tx repository.AuthRepository, t *model.DeviceTransfer, now time.Time, hasPackage bool) error {
	others, err := tx.OtherActiveDevices(ctx, t.UserID, t.ToDeviceID)
	if err != nil {
		return err
	}
	moved := others
	if t.FromDeviceID != t.ToDeviceID && !contains(moved, t.FromDeviceID) {
		moved = append(moved, t.FromDeviceID)
	}
	for _, id := range moved {
		if err := tx.DeactivateDevice(ctx, id); err != nil {
			return err
		}
		if err := tx.RevokeDeviceSessions(ctx, id, model.RevokeMoved, now); err != nil {
			return err
		}
	}
	if err := tx.SetDeviceActive(ctx, t.ToDeviceID); err != nil {
		return err
	}
	t.Status, t.ResolvedAt = model.TransferCompleted, &now
	if err := tx.ResolveTransfer(ctx, t.ID, model.TransferCompleted, now); err != nil {
		return err
	}

	to, err := tx.FindDeviceByID(ctx, t.ToDeviceID)
	if err != nil {
		return err
	}
	msg := notifier.Render(ctx, model.TplSessionMoved, notifier.Vars{"to_device_name": to.DeviceNameOr(unknownDeviceName)})
	for _, id := range moved {
		target := id
		if err := tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
			ID:             newID(),
			TargetUserID:   t.UserID,
			TargetDeviceID: &target,
			DedupeKey:      "session_moved:" + t.ID + ":" + id,
			Payload: model.NotifPayload{
				Title: msg.Title,
				Body:  msg.Body,
				Data: map[string]string{
					"type":                  model.NotifSessionRevoked,
					"reason":                model.RevokeMoved,
					notifier.DataKeyChannel: model.AndroidChannelFamilyAlert,
					notifier.DataKeyRoute:   notifier.RouteHome,
				},
			},
		}); err != nil {
			return err
		}
	}

	if !hasPackage && t.FromDeviceID != t.ToDeviceID {
		pruned, dismissed, err := tx.PrunePatientPlansOnEmptyTransfer(ctx, t.UserID, now)
		if err != nil {
			return err
		}
		observerIDs, err := tx.FindActiveObserverIDsForPatient(ctx, t.UserID)
		if err != nil {
			return err
		}
		for _, d := range dismissed {
			for _, obsID := range observerIDs {
				if err := tx.EnqueueOutbox(ctx, notifier.BuildDoseDismissItem(t.UserID, d.OccurrenceID, obsID, d.Reason)); err != nil {
					return err
				}
			}
		}
		if pruned && len(observerIDs) > 0 {
			patientName := "keluarga kamu"
			if patient, err := tx.FindUserByID(ctx, t.UserID); err == nil && patient != nil {
				if n := strings.TrimSpace(patient.DisplayName); n != "" {
					patientName = n
				}
			}
			emptyMsg := notifier.Render(ctx, model.TplDeviceTransferredEmpty, notifier.Vars{
				"patient_name": patientName,
			})
			for _, obsID := range observerIDs {
				if err := tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
					ID:           newID(),
					TargetUserID: obsID,
					DedupeKey:    "device_transferred_empty:" + t.ID + ":" + obsID,
					Payload: model.NotifPayload{
						Title: emptyMsg.Title,
						Body:  emptyMsg.Body,
						Data: notifier.WithTemplateDialog(emptyMsg, map[string]string{
							"type":                  model.NotifDeviceTransferredEmpty,
							"patient_id":            t.UserID,
							notifier.DataKeyRefresh: "observed_today",
							notifier.DataKeyChannel: model.AndroidChannelFamilyAlert,
							notifier.DataKeyRoute:   notifier.RouteObserved(t.UserID),
						}),
						TTLSeconds: int(24 * time.Hour / time.Second),
					},
				}); err != nil {
					return err
				}
			}
			cache.InvalidateFamilyPatient(ctx, t.UserID, observerIDs...)
		} else if pruned {
			cache.InvalidateFamilyPatient(ctx, t.UserID)
		}
	}

	slog.InfoContext(ctx, "transfer: akun dipindahkan", "transfer_id", t.ID, "user_id", t.UserID, "moved", len(moved), "has_package", hasPackage)
	cache.InvalidateSessionUser(ctx, t.UserID)
	notifier.WakeOutbox()
	return nil
}

func (s *deviceTransferService) view(ctx context.Context, repo repository.AuthRepository, t *model.DeviceTransfer) (*model.TransferView, error) {
	hasPackage, err := repo.HasTransferPackage(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	v := &model.TransferView{
		ID:            t.ID,
		Status:        t.Status,
		AutoApproveAt: t.AutoApproveAt,
		CreatedAt:     t.CreatedAt,
		ResolvedAt:    t.ResolvedAt,
		PublicKey:     t.RecipientPublicKey,
		HasPackage:    hasPackage,
	}
	if t.FromDeviceID != t.ToDeviceID {
		from, err := repo.FindDeviceByID(ctx, t.FromDeviceID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if from != nil {
			seen := from.LastSeenAt
			v.FromDevice = &model.ActiveDeviceInfo{DeviceName: from.DeviceName, LastSeenAt: &seen}
		}
	}
	to, err := repo.FindDeviceByID(ctx, t.ToDeviceID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if to != nil {
		v.ToDevice.DeviceName = to.DeviceName
	}
	return v, nil
}

func contains(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}
