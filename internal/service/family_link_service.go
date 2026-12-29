package service

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Error khusus fitur linking (handler memetakan ke status code).
var (
	ErrLinkNotFound     = errors.New("relasi tidak ditemukan")
	ErrInviteInvalid    = errors.New("kode undangan tidak valid atau sudah dipakai")
	ErrInviteExpired    = errors.New("kode undangan sudah kedaluwarsa")
	ErrLinkForbidden    = errors.New("tidak berhak atas relasi ini")
	ErrSelfLink         = errors.New("tidak bisa memantau diri sendiri")
	ErrLinkWrongState   = errors.New("relasi tidak dalam status yang tepat untuk aksi ini")
	ErrAlreadyMonitored = errors.New("sudah ada relasi aktif dengan observer ini")
)

const (
	// Alfabet tanpa karakter ambigu: tanpa 0/O, 1/I/L (§12.2).
	inviteAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"
	inviteCodeLen  = 8
	inviteTTL      = 15 * time.Minute
)

type FamilyLinkService interface {
	Invite(ctx context.Context, patientID string) (*model.InviteResponse, error)
	Claim(ctx context.Context, observerID, code string) (*model.ClaimResult, error)
	Approve(ctx context.Context, patientID, linkID string) error
	Reject(ctx context.Context, patientID, linkID string) error
	Revoke(ctx context.Context, patientID, linkID string) error
	// Leave dipakai Observer untuk berhenti memantau (active) atau membatalkan permintaan (claimed).
	Leave(ctx context.Context, observerID, linkID string) error
	// SetLevel mengubah level izin relasi aktif (§12.3). Naik ke MANAGE_LIMITED mensyaratkan PIN
	// sudah aktif (§12.2); turun dari MANAGE_LIMITED membatalkan proposal pending (§12.6).
	SetLevel(ctx context.Context, patientID, linkID, level string) error
	// UpgradeToManage = SetLevel(..., MANAGE_LIMITED). Dipertahankan untuk POST /links/upgrade.
	UpgradeToManage(ctx context.Context, patientID, linkID string) error
	ListObservers(ctx context.Context, patientID string) ([]model.ObserverView, error)
	// Authorize: kembalikan link aktif atau ErrLinkForbidden. Dicek TIAP request supaya revoke
	// berlaku seketika (§12.6).
	Authorize(ctx context.Context, patientID, observerID string) (*model.FamilyLink, error)
}

type familyLinkService struct {
	repo  repository.FamilyLinkRepository
	users repository.UserRepository
	e2ee  repository.FamilyE2EERepository
	now   func() time.Time
}

func NewFamilyLinkService(repo repository.FamilyLinkRepository, users repository.UserRepository) FamilyLinkService {
	return NewFamilyLinkServiceWithE2EE(repo, users, nil)
}

func NewFamilyLinkServiceWithE2EE(
	repo repository.FamilyLinkRepository, users repository.UserRepository, e2ee repository.FamilyE2EERepository,
) FamilyLinkService {
	return &familyLinkService{repo: repo, users: users, e2ee: e2ee, now: func() time.Time { return time.Now().UTC() }}
}

// Invite dibuat Patient: hasilkan kode 8 karakter, simpan HASH-nya, berlaku 15 menit.
func (s *familyLinkService) Invite(ctx context.Context, patientID string) (*model.InviteResponse, error) {
	code, err := generateCode()
	if err != nil {
		return nil, err
	}
	now := s.now()
	expiresAt := now.Add(inviteTTL)
	hash := hashCode(code)

	link := &model.FamilyLink{
		ID:              newID(),
		PatientID:       patientID,
		InviteCodeHash:  &hash,
		PermissionLevel: model.LevelViewBasic,
		Status:          model.LinkPending,
		ExpiresAt:       &expiresAt,
		CreatedAt:       now,
	}

	err = s.repo.Transaction(ctx, func(tx repository.FamilyLinkRepository) error {
		if err := tx.Create(ctx, link); err != nil {
			return err
		}
		return tx.InsertAudit(ctx, auditRow(link.ID, &patientID, model.AuditInvite, nil, &link.PermissionLevel, now))
	})
	if err != nil {
		return nil, err
	}

	// Kode mentah hanya dikembalikan di sini; server tidak pernah menyimpannya apa adanya.
	return &model.InviteResponse{LinkID: link.ID, Code: code, ExpiresAt: expiresAt}, nil
}

// Claim dipakai Observer: tukar kode dengan relasi berstatus 'claimed' (menunggu approve Patient).
// Patient diberi tahu lewat outbox dalam transaksi yang sama (§14.7).
func (s *familyLinkService) Claim(ctx context.Context, observerID, code string) (*model.ClaimResult, error) {
	hash := hashCode(normalizeCode(code))
	now := s.now()

	observerName, err := s.displayName(ctx, observerID)
	if err != nil {
		return nil, err
	}

	// denied: lihat manageService.CreateProposal. Kode kedaluwarsa ditandai 'expired' dan itu
	// harus tetap tersimpan walau klaimnya ditolak, jadi transaksinya commit dulu.
	var (
		result *model.FamilyLink
		denied error
	)
	err = s.repo.Transaction(ctx, func(tx repository.FamilyLinkRepository) error {
		link, err := tx.FindPendingByCodeHash(ctx, hash)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			denied = ErrInviteInvalid
			return nil
		}
		if err != nil {
			return err
		}

		if link.ExpiresAt != nil && !now.Before(*link.ExpiresAt) {
			link.Status = model.LinkExpired
			link.InviteCodeHash = nil
			denied = ErrInviteExpired
			return tx.Update(ctx, link)
		}
		if link.PatientID == observerID {
			denied = ErrSelfLink
			return nil
		}
		// Sudah memantau patient ini: kode tidak dibakar, Patient bisa memakainya untuk orang lain.
		if _, err := tx.FindActiveLink(ctx, link.PatientID, observerID); err == nil {
			denied = ErrAlreadyMonitored
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		// Konsumsi kode: sekali pakai. Status -> claimed, menunggu approve Patient (no auto-approve).
		link.ObserverID = &observerID
		link.Status = model.LinkClaimed
		link.InviteCodeHash = nil // kode terbakar, tidak bisa diklaim lagi
		if err := tx.Update(ctx, link); err != nil {
			return err
		}
		if err := tx.InsertAudit(ctx, auditRow(link.ID, &observerID, model.AuditClaim, nil, nil, now)); err != nil {
			return err
		}
		msg := notifier.Render(ctx, model.TplLinkClaimed, notifier.Vars{"observer_name": observerName})
		if err := tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
			ID:           newID(),
			TargetUserID: link.PatientID,
			DedupeKey:    "link_claimed:" + link.ID,
			Payload: model.NotifPayload{
				Title: msg.Title,
				Body:  msg.Body,
				Data: notifier.WithTemplateDialog(msg, map[string]string{
					"type": "link_claimed", "link_id": link.ID,
					"observer_name":           observerName,
					notifier.DataKeyChannel:   model.AndroidChannelFamilyAlert,
					notifier.DataKeyRoute:     notifier.RouteFamilyManage,
					notifier.DataKeyRefresh:   "family",
					notifier.DataKeyDedupeKey: "link_claimed:" + link.ID,
				}),
			},
		}); err != nil {
			return err
		}
		result = link
		return nil
	})
	if err != nil {
		return nil, err
	}
	if denied != nil {
		return nil, denied
	}
	cache.InvalidateFamilyPatient(ctx, result.PatientID, observerID)
	notifier.WakeOutbox()

	patientName, err := s.displayName(ctx, result.PatientID)
	if err != nil {
		return nil, err
	}
	return &model.ClaimResult{
		LinkID: result.ID, Status: result.Status, PatientID: result.PatientID, PatientName: patientName,
	}, nil
}

// Approve dipakai Patient: ubah relasi 'claimed' menjadi 'active'. Tidak ada auto-approve (§12.2).
func (s *familyLinkService) Approve(ctx context.Context, patientID, linkID string) error {
	now := s.now()
	var observerID string
	err := s.repo.Transaction(ctx, func(tx repository.FamilyLinkRepository) error {
		link, err := s.ownedLink(ctx, tx, patientID, linkID)
		if err != nil {
			return err
		}
		if link.Status != model.LinkClaimed {
			return ErrLinkWrongState
		}
		if _, err := tx.FindActiveLink(ctx, patientID, *link.ObserverID); err == nil {
			return ErrAlreadyMonitored
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		if link.ObserverID != nil {
			observerID = *link.ObserverID
		}
		link.Status = model.LinkActive
		link.ActivatedAt = &now
		if err := tx.Update(ctx, link); err != nil {
			return err
		}
		if err := tx.InsertAudit(ctx, auditRow(link.ID, &patientID, model.AuditApprove, nil, &link.PermissionLevel, now)); err != nil {
			return err
		}
		return enqueueObserverSilentRefresh(ctx, tx, link.ObserverID, patientID, link.ID, "approved")
	})
	// Dua approve bersamaan untuk pasangan yang sama: yang kalah menabrak idx_link_active.
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ErrAlreadyMonitored
	}
	if err == nil {
		cache.InvalidateFamilyPatient(ctx, patientID, observerID)
		notifier.WakeOutbox()
	}
	return err
}

// Reject dipakai Patient: tolak relasi 'claimed' -> revoked.
func (s *familyLinkService) Reject(ctx context.Context, patientID, linkID string) error {
	now := s.now()
	return s.transitionToRevoked(ctx, patientID, linkID, model.AuditReject, now, func(status string) error {
		if status != model.LinkClaimed {
			return ErrLinkWrongState
		}
		return nil
	})
}

// Revoke dipakai Patient: cabut relasi 'active' -> revoked. Berlaku seketika karena endpoint
// Observer mengecek status tiap request (§12.6).
func (s *familyLinkService) Revoke(ctx context.Context, patientID, linkID string) error {
	now := s.now()
	return s.transitionToRevoked(ctx, patientID, linkID, model.AuditRevoke, now, func(status string) error {
		if status != model.LinkActive && status != model.LinkClaimed {
			return ErrLinkWrongState
		}
		return nil
	})
}

// transitionToRevoked berbagi logika Reject/Revoke: cek kepemilikan + status, set revoked, audit,
// dan membatalkan semua proposal pending milik link ini dalam transaksi yang sama (§12.6, §14.8)
// -- tidak ada window proposal lama yang masih bisa diterapkan setelah haknya dicabut.
func (s *familyLinkService) transitionToRevoked(
	ctx context.Context, patientID, linkID, action string, now time.Time,
	checkStatus func(status string) error,
) error {
	var observerID string
	err := s.repo.Transaction(ctx, func(tx repository.FamilyLinkRepository) error {
		link, err := s.ownedLink(ctx, tx, patientID, linkID)
		if err != nil {
			return err
		}
		if err := checkStatus(link.Status); err != nil {
			return err
		}

		if link.ObserverID != nil {
			observerID = *link.ObserverID
		}
		link.Status = model.LinkRevoked
		link.RevokedAt = &now
		if err := tx.Update(ctx, link); err != nil {
			return err
		}
		if err := tx.CancelPendingProposalsByLink(ctx, link.ID, now); err != nil {
			return err
		}
		return tx.InsertAudit(ctx, auditRow(link.ID, &patientID, action, &link.PermissionLevel, nil, now))
	})
	if err == nil {
		if s.e2ee != nil {
			if derr := s.e2ee.DeleteKeysByLink(ctx, linkID); derr != nil {
				slog.Warn("revoke gagal hapus family_link_keys", "link_id", linkID, "err", derr)
			}
		}
		cache.InvalidateFamilyPatient(ctx, patientID, observerID)
	}
	return err
}

// Leave dipakai Observer untuk berhenti memantau relasi aktif atau membatalkan klaim yang masih
// menunggu persetujuan. Proposal pending & kunci E2EE ikut dibersihkan, dan Patient menerima
// silent refresh agar daftar "Memantau saya" langsung ter-update.
func (s *familyLinkService) Leave(ctx context.Context, observerID, linkID string) error {
	if !isUUID(linkID) {
		return fmt.Errorf("%w: link_id harus UUID", ErrValidation)
	}
	now := s.now()
	var patientID string
	err := s.repo.Transaction(ctx, func(tx repository.FamilyLinkRepository) error {
		link, err := tx.FindByID(ctx, linkID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrLinkNotFound
		}
		if err != nil {
			return err
		}
		if link.ObserverID == nil || *link.ObserverID != observerID {
			return ErrLinkForbidden
		}
		if link.Status != model.LinkActive && link.Status != model.LinkClaimed {
			return ErrLinkWrongState
		}

		patientID = link.PatientID
		link.Status = model.LinkRevoked
		link.RevokedAt = &now
		if err := tx.Update(ctx, link); err != nil {
			return err
		}
		if err := tx.CancelPendingProposalsByLink(ctx, link.ID, now); err != nil {
			return err
		}
		if err := tx.InsertAudit(ctx, auditRow(link.ID, &observerID, model.AuditLeave, &link.PermissionLevel, nil, now)); err != nil {
			return err
		}
		return enqueuePatientSilentRefresh(ctx, tx, patientID, link.ID, "left")
	})
	if err == nil {
		if s.e2ee != nil {
			if derr := s.e2ee.DeleteKeysByLink(ctx, linkID); derr != nil {
				slog.Warn("leave gagal hapus family_link_keys", "link_id", linkID, "err", derr)
			}
		}
		cache.InvalidateFamilyPatient(ctx, patientID, observerID)
		notifier.WakeOutbox()
	}
	return err
}

func (s *familyLinkService) SetLevel(ctx context.Context, patientID, linkID, level string) error {
	switch level {
	case model.LevelViewBasic, model.LevelViewFull, model.LevelManageLimited:
	default:
		return fmt.Errorf("%w: level harus VIEW_BASIC, VIEW_FULL, atau MANAGE_LIMITED", ErrValidation)
	}
	if level == model.LevelManageLimited {
		// PIN wajib aktif dulu (§12.2): tanpa PIN, relasi MANAGE_LIMITED tidak bisa dipakai, dan
		// Patient perlu tahu itu sekarang, bukan saat proposal pertama ditolak.
		ok, err := s.users.HasManagePin(ctx, patientID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrPinNotSet
		}
	}

	now := s.now()
	changed := false
	var observerID string
	err := s.repo.Transaction(ctx, func(tx repository.FamilyLinkRepository) error {
		link, err := s.ownedLink(ctx, tx, patientID, linkID)
		if err != nil {
			return err
		}
		if link.Status != model.LinkActive {
			return ErrLinkWrongState
		}
		from := link.PermissionLevel
		if from == level {
			return nil
		}

		if link.ObserverID != nil {
			observerID = *link.ObserverID
		}
		link.PermissionLevel = level
		if err := tx.Update(ctx, link); err != nil {
			return err
		}
		// Hak edit dicabut seketika: proposal lama tidak boleh masih bisa diterapkan (§12.6).
		if from == model.LevelManageLimited {
			if err := tx.CancelPendingProposalsByLink(ctx, link.ID, now); err != nil {
				return err
			}
		}
		to := level
		if err := tx.InsertAudit(ctx, auditRow(link.ID, &patientID, model.AuditChangeLevel, &from, &to, now)); err != nil {
			return err
		}
		changed = true
		return enqueueObserverSilentRefresh(ctx, tx, link.ObserverID, patientID, link.ID, "level_"+level)
	})
	if err == nil && changed {
		if level == model.LevelViewBasic && s.e2ee != nil {
			if derr := s.e2ee.DeleteKeysByLink(ctx, linkID); derr != nil {
				slog.Warn("downgrade VIEW_BASIC gagal hapus family_link_keys", "link_id", linkID, "err", derr)
			}
		}
		cache.InvalidateFamilyPatient(ctx, patientID, observerID)
		notifier.WakeOutbox()
	}
	return err
}

func (s *familyLinkService) UpgradeToManage(ctx context.Context, patientID, linkID string) error {
	return s.SetLevel(ctx, patientID, linkID, model.LevelManageLimited)
}

func (s *familyLinkService) ListObservers(ctx context.Context, patientID string) ([]model.ObserverView, error) {
	views, err := s.repo.ListObserverViews(ctx, patientID)
	if views == nil {
		views = []model.ObserverView{}
	}
	return views, err
}

// Authorize adalah inti ReBAC: endpoint Observer memanggil ini TIAP request. Kalau tidak ada
// relasi aktif (belum pernah ada, atau sudah di-revoke), balas ErrLinkForbidden -> 403.
func (s *familyLinkService) Authorize(ctx context.Context, patientID, observerID string) (*model.FamilyLink, error) {
	link, err := s.repo.FindActiveLink(ctx, patientID, observerID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrLinkForbidden
	}
	if err != nil {
		return nil, err
	}
	return link, nil
}

// --- helpers ---

// ownedLink membaca link dan memastikan pemanggil adalah Patient pemiliknya.
func (s *familyLinkService) ownedLink(ctx context.Context, tx repository.FamilyLinkRepository, patientID, linkID string) (*model.FamilyLink, error) {
	if !isUUID(linkID) {
		return nil, fmt.Errorf("%w: link_id harus UUID", ErrValidation)
	}
	link, err := tx.FindByID(ctx, linkID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrLinkNotFound
	}
	if err != nil {
		return nil, err
	}
	if link.PatientID != patientID {
		return nil, ErrLinkForbidden // hanya pemilik data yang boleh mengubah relasinya
	}
	return link, nil
}

// displayName untuk teks notifikasi dan balasan klaim. Nama kosong diganti kata netral.
func (s *familyLinkService) displayName(ctx context.Context, userID string) (string, error) {
	name, err := s.users.DisplayName(ctx, userID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "Seseorang", nil
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" {
		return "Seseorang", nil
	}
	return name, nil
}

func auditRow(linkID string, actorID *string, action string, from, to *string, now time.Time) *model.PermissionAudit {
	return &model.PermissionAudit{
		ID:        newID(),
		LinkID:    &linkID,
		ActorID:   actorID,
		Action:    action,
		FromLevel: from,
		ToLevel:   to,
		At:        now,
	}
}

// enqueueObserverSilentRefresh mengirim data message senyap (tanpa notifikasi) agar UI Observer
// yang sedang terbuka langsung menyegarkan izin/status tanpa polling.
func enqueueObserverSilentRefresh(
	ctx context.Context,
	tx repository.FamilyLinkRepository,
	observerID *string,
	patientID, linkID, reason string,
) error {
	if observerID == nil || *observerID == "" {
		return nil
	}
	return tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
		ID:           newID(),
		TargetUserID: *observerID,
		DedupeKey:    "link_refresh:" + linkID + ":" + reason + ":" + newID(),
		Payload: model.NotifPayload{
			Data: map[string]string{
				"type":       "link_updated",
				"patient_id": patientID,
				"refresh":    "family_and_observed",
			},
			TTLSeconds: 300,
		},
	})
}

// enqueuePatientSilentRefresh mengirim data message senyap agar tab Keluarga Patient langsung
// menyegarkan daftar pemantau saat Observer berhenti memantau atau membatalkan klaim.
func enqueuePatientSilentRefresh(
	ctx context.Context,
	tx repository.FamilyLinkRepository,
	patientID, linkID, reason string,
) error {
	if patientID == "" {
		return nil
	}
	return tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
		ID:           newID(),
		TargetUserID: patientID,
		DedupeKey:    "link_patient_refresh:" + linkID + ":" + reason + ":" + newID(),
		Payload: model.NotifPayload{
			Data: map[string]string{
				"type":    "link_updated",
				"link_id": linkID,
				"refresh": "family",
			},
			TTLSeconds: 300,
		},
	})
}

// normalizeCode: kode diketik manusia (atau dibaca dari chat). Huruf kecil, spasi, dan tanda
// hubung diterima; alfabet kodenya sendiri hanya huruf besar dan angka (§12.2).
func normalizeCode(code string) string {
	code = strings.ToUpper(code)
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '\t' || r == '\n' {
			return -1
		}
		return r
	}, code)
}

// generateCode menghasilkan kode 8 karakter dari alfabet tanpa karakter ambigu, memakai
// crypto/rand. Rejection sampling supaya distribusi merata (tanpa bias modulo).
func generateCode() (string, error) {
	out := make([]byte, inviteCodeLen)
	max := byte(len(inviteAlphabet))
	limit := byte(256 - (256 % int(max)))
	buf := make([]byte, 1)
	for i := 0; i < inviteCodeLen; {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate kode: %w", err)
		}
		if buf[0] >= limit {
			continue // buang untuk hindari bias modulo
		}
		out[i] = inviteAlphabet[buf[0]%max]
		i++
	}
	return string(out), nil
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}
