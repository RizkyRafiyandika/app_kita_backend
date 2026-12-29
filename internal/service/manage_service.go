package service

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Error khusus fitur manage/proposal.
var (
	ErrPinNotSet       = errors.New("PIN Penanggung Jawab belum diaktifkan Patient")
	ErrPinWrong        = errors.New("PIN salah")
	ErrPinRateLimited  = errors.New("terlalu banyak percobaan PIN, coba lagi nanti")
	ErrNotManageLink   = errors.New("relasi ini tidak punya izin mengajukan perubahan")
	ErrProposalInvalid = errors.New("proposal tidak valid")
	ErrProposalState   = errors.New("proposal tidak dalam status untuk aksi ini")
	ErrProposalForbid  = errors.New("tidak berhak atas proposal ini")
	ErrProposalIDTaken = errors.New("id proposal sudah dipakai untuk usulan lain")
)

const (
	pinMinLen        = 4
	pinMaxLen        = 12
	pinFailWindow    = 15 * time.Minute
	pinMaxFailWindow = 5 // 5 gagal / 15 menit per (patient, actor) -> blokir (§12.6)

	// Batas wajar proposed_value per field (§6.4: divalidasi di server saat masuk, lalu sekali
	// lagi di HP Patient saat diterapkan -- server bukan penjaga kebenaran medis, cuma penyalur).
	maxScheduleTimes = 8
	maxDosageNote    = 200
	maxStockCount    = 9999
)

type ManageService interface {
	// SetPin: Patient mengaktifkan/mengganti PIN step-up.
	SetPin(ctx context.Context, patientID, pin string) error
	// CreateProposal: Penanggung Jawab mengajukan perubahan. Rate limit pin_attempts dicek
	// SEBELUM bcrypt.Compare (§12.6). Sukses -> simpan proposal pending + FCM ke HP Patient.
	// Idempoten per id: kirim ulang id yang sama mengembalikan proposal yang sudah ada.
	CreateProposal(ctx context.Context, proposedBy string, req model.CreateProposalRequest) (*model.EditProposal, error)
	// ListPending: Patient melihat proposal yang menunggu konfirmasinya.
	ListPending(ctx context.Context, patientID string) ([]model.EditProposal, error)
	// Resolve: Patient menerima (applied) atau menolak (rejected) sebuah proposal.
	Resolve(ctx context.Context, patientID, proposalID, decision string) error
	// ExpireOverdue: proposal pending yang lewat 48 jam jadi 'expired' (§6.4), dicatat di audit,
	// dan pengusulnya diberi tahu. Dipanggil berkala oleh scheduler.Janitor.
	ExpireOverdue(ctx context.Context) (int, error)
}

type manageService struct {
	manage repository.ManageRepository
	links  repository.FamilyLinkRepository
	now    func() time.Time
}

func NewManageService(m repository.ManageRepository, l repository.FamilyLinkRepository) ManageService {
	return &manageService{manage: m, links: l, now: func() time.Time { return time.Now().UTC() }}
}

func (s *manageService) SetPin(ctx context.Context, patientID, pin string) error {
	if len(pin) < pinMinLen || len(pin) > pinMaxLen {
		return fmt.Errorf("%w: PIN harus %d-%d karakter", ErrValidation, pinMinLen, pinMaxLen)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.manage.SetManagePin(ctx, patientID, string(hash), s.now())
}

func (s *manageService) CreateProposal(ctx context.Context, proposedBy string, req model.CreateProposalRequest) (*model.EditProposal, error) {
	if err := validateProposalInput(req); err != nil {
		return nil, err
	}
	value, err := canonicalProposedValue(req.Field, req.ProposedValue)
	if err != nil {
		return nil, err
	}
	now := s.now()

	// 1) Verifikasi link: harus MANAGE_LIMITED aktif, dan proposedBy adalah observer-nya.
	link, err := s.links.FindByID(ctx, req.LinkID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotManageLink
	}
	if err != nil {
		return nil, err
	}
	if link.Status != model.LinkActive || link.PermissionLevel != model.LevelManageLimited ||
		link.ObserverID == nil || *link.ObserverID != proposedBy {
		return nil, ErrNotManageLink
	}
	patientID := link.PatientID

	// Retry klien (respons 202 hilang di jalan) dengan id yang sama: kembalikan yang sudah ada,
	// tanpa memeriksa PIN lagi -- PIN-nya sudah lolos saat proposal itu dibuat.
	if existing, err := s.manage.FindProposalByID(ctx, req.ID); err == nil {
		if existing.ProposedBy == proposedBy && existing.LinkID == req.LinkID {
			return existing, nil
		}
		return nil, ErrProposalIDTaken
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	// denied diisi saat pengajuan ditolak. Transaksinya tetap commit (fn mengembalikan nil) supaya
	// percobaan PIN yang gagal benar-benar tersimpan -- kalau error dikembalikan dari dalam
	// transaksi, baris pin_attempts ikut ter-rollback dan rate limit tidak pernah aktif. Pola sama
	// dengan authService.Refresh.
	var (
		created *model.EditProposal
		denied  error
	)
	err = s.manage.Transaction(ctx, func(tx repository.ManageRepository) error {
		// 2) Ambil hash PIN sambil mengunci baris user Patient: percobaan paralel untuk Patient yang
		// sama antre, jadi dua tebakan bersamaan tidak bisa sama-sama melihat "baru 4 gagal".
		hash, set, err := tx.GetManagePinHashForUpdate(ctx, patientID)
		if err != nil {
			return err
		}
		if !set {
			denied = ErrPinNotSet
			return nil
		}

		// 3) Rate limit SEBELUM bcrypt: 5 gagal / 15 menit per (patient, actor).
		fails, err := tx.CountRecentFailedAttempts(ctx, patientID, proposedBy, now.Add(-pinFailWindow))
		if err != nil {
			return err
		}
		if fails >= pinMaxFailWindow {
			denied = ErrPinRateLimited
			return nil
		}

		// 4) Verifikasi PIN (bcrypt). Catat percobaan (sukses/gagal) untuk rate limit + audit.
		pinOK := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Pin)) == nil
		if err := tx.InsertAttempt(ctx, &model.PinAttempt{
			ID: newID(), PatientID: patientID, ActorID: proposedBy,
			Succeeded: pinOK, AttemptedAt: now,
		}); err != nil {
			return err
		}
		if !pinOK {
			denied = ErrPinWrong
			return nil
		}

		// 5) Simpan proposal pending. Server TIDAK menerapkan nilainya (§6.4).
		p := &model.EditProposal{
			ID: req.ID, PatientID: patientID, LinkID: req.LinkID, ProposedBy: proposedBy,
			ItemID: req.ItemID, Field: req.Field, ProposedValue: value,
			Status: model.ProposalPending, CreatedAt: now, ExpiresAt: now.Add(model.ProposalTTL),
		}
		if err := tx.CreateProposal(ctx, p); err != nil {
			return err
		}

		// 6) Beri tahu HP Patient lewat outbox yang sudah ada (dedupe = proposal_id).
		// Kirim juga field usulan (tanpa nama obat asli karena nama lokal hanya di HP Patient)
		// supaya dialog foreground di HP Patient bisa langsung menampilkan perbandingan & terima/tolak.
		observerName, _ := tx.GetDisplayName(ctx, proposedBy)
		if strings.TrimSpace(observerName) == "" {
			observerName = "Penanggung jawab"
		}
		msg := notifier.Render(ctx, model.TplProposalCreated, nil)
		if err := tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
			ID: newID(), TargetUserID: patientID,
			DedupeKey: "proposal:" + p.ID,
			Payload: model.NotifPayload{
				Title: msg.Title,
				Body:  msg.Body,
				Data: notifier.WithTemplateDialog(msg, map[string]string{
					"type": "edit_proposal", "proposal_id": p.ID,
					"item_id": p.ItemID, "field": p.Field,
					"proposed_value": string(p.ProposedValue),
					"expires_at":     p.ExpiresAt.UTC().Format(time.RFC3339),
					"observer_name":  observerName,
					notifier.DataKeyChannel:   model.AndroidChannelFamilyAlert,
					notifier.DataKeyRoute:     notifier.RouteFamilyManage,
					notifier.DataKeyRefresh:   "proposal",
					notifier.DataKeyDedupeKey: "proposal:" + p.ID,
				}),
			},
		}); err != nil {
			return err
		}
		created = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	if denied != nil {
		return nil, denied
	}
	if created != nil {
		cache.InvalidateFamilyUsers(ctx, created.PatientID)
	}
	notifier.WakeOutbox()
	return created, nil
}

func (s *manageService) ListPending(ctx context.Context, patientID string) ([]model.EditProposal, error) {
	rows, err := s.manage.ListPendingByPatient(ctx, patientID, s.now())
	if rows == nil {
		rows = []model.EditProposal{}
	}
	return rows, err
}

func (s *manageService) Resolve(ctx context.Context, patientID, proposalID, decision string) error {
	if decision != model.ProposalApplied && decision != model.ProposalRejected {
		return fmt.Errorf("%w: keputusan harus applied atau rejected", ErrValidation)
	}
	if !isUUID(proposalID) {
		return ErrProposalInvalid
	}
	now := s.now()

	// denied: proposal yang ternyata kedaluwarsa tetap harus tersimpan 'expired' (+ audit + notif)
	// walau keputusan Patient ditolak, jadi transaksinya commit dulu.
	var denied error
	err := s.manage.Transaction(ctx, func(tx repository.ManageRepository) error {
		p, err := tx.FindProposalByID(ctx, proposalID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			denied = ErrProposalInvalid
			return nil
		}
		if err != nil {
			return err
		}
		// Hanya Patient pemilik yang boleh memutuskan (§6.4).
		if p.PatientID != patientID {
			denied = ErrProposalForbid
			return nil
		}
		if p.Status != model.ProposalPending {
			denied = ErrProposalState
			return nil
		}

		status := decision
		if !now.Before(p.ExpiresAt) {
			// Sudah lewat 48 jam: tandai expired, bukan applied (§6.4).
			status = model.ProposalExpired
			denied = ErrProposalState
		}
		ok, err := tx.ResolveProposal(ctx, proposalID, status, now)
		if err != nil {
			return err
		}
		if !ok {
			// Baris sudah berubah status di antara baca & tulis (balapan).
			denied = ErrProposalState
			return nil
		}
		actor := &patientID
		if status == model.ProposalExpired {
			actor = nil
		}
		return recordResolution(ctx, tx, p, status, actor, now)
	})
	if err != nil {
		return err
	}
	cache.InvalidateFamilyUsers(ctx, patientID)
	notifier.WakeOutbox()
	return denied
}

func (s *manageService) ExpireOverdue(ctx context.Context) (int, error) {
	now := s.now()
	expired := 0
	err := s.manage.Transaction(ctx, func(tx repository.ManageRepository) error {
		rows, err := tx.ExpireOverdue(ctx, now)
		if err != nil {
			return err
		}
		for i := range rows {
			if err := recordResolution(ctx, tx, &rows[i], model.ProposalExpired, nil, now); err != nil {
				return err
			}
		}
		expired = len(rows)
		return nil
	})
	if err == nil && expired > 0 {
		notifier.WakeOutbox()
	}
	return expired, err
}

// recordResolution: setiap proposal yang selesai (diterapkan, ditolak, kedaluwarsa) dicatat di
// permission_audit (§12.6) dan dikabarkan ke Penanggung Jawab yang mengusulkannya (§14.11
// "notif hasil"). actor nil = sistem (kedaluwarsa).
func recordResolution(ctx context.Context, tx repository.ManageRepository, p *model.EditProposal, status string, actor *string, now time.Time) error {
	var action, key string
	switch status {
	case model.ProposalApplied:
		action, key = model.AuditProposalApplied, model.TplProposalApplied
	case model.ProposalRejected:
		action, key = model.AuditProposalRejected, model.TplProposalRejected
	default:
		action, key = model.AuditProposalExpired, model.TplProposalExpired
	}
	msg := notifier.Render(ctx, key, nil)

	if err := tx.InsertAudit(ctx, &model.PermissionAudit{
		ID: newID(), LinkID: &p.LinkID, ActorID: actor, Action: action, ProposalID: &p.ID, At: now,
	}); err != nil {
		return err
	}
	return tx.EnqueueOutbox(ctx, &model.NotificationOutbox{
		ID: newID(), TargetUserID: p.ProposedBy,
		DedupeKey: "proposal_result:" + p.ID,
		Payload: model.NotifPayload{
			Title: msg.Title,
			Body:  msg.Body,
			Data: notifier.WithTemplateDialog(msg, map[string]string{
				"type": "edit_proposal_result", "proposal_id": p.ID,
				"patient_id": p.PatientID, "status": status,
				notifier.DataKeyChannel:   model.AndroidChannelFamilyAlert,
				notifier.DataKeyRoute:     notifier.RouteObserved(p.PatientID),
				notifier.DataKeyRefresh:   "proposal_result",
				notifier.DataKeyDedupeKey: "proposal_result:" + p.ID + ":" + status,
			}),
		},
	})
}

func validateProposalInput(req model.CreateProposalRequest) error {
	if !isUUID(req.ID) {
		return fmt.Errorf("%w: id harus UUID", ErrValidation)
	}
	if !isUUID(req.LinkID) {
		return fmt.Errorf("%w: link_id harus UUID", ErrValidation)
	}
	if !isUUID(req.ItemID) {
		return fmt.Errorf("%w: item_id harus UUID", ErrValidation)
	}
	switch req.Field {
	case model.FieldScheduleTimes, model.FieldDosageNote, model.FieldStockCount:
	default:
		return fmt.Errorf("%w: field tidak diizinkan", ErrValidation)
	}
	if len(req.ProposedValue) == 0 {
		return fmt.Errorf("%w: proposed_value wajib diisi", ErrValidation)
	}
	if req.Pin == "" {
		return fmt.Errorf("%w: pin wajib diisi", ErrValidation)
	}
	return nil
}

// canonicalProposedValue memvalidasi bentuk + rentang proposed_value per field dan
// mengembalikan JSON yang sudah dirapikan. Kontraknya:
//
//	SCHEDULE_TIMES  {"times": ["07:00", "19:00"]}   1-8 jam "HH:mm", unik, diurutkan
//	DOSAGE_NOTE     {"dosage_note": "..."}          1-200 karakter
//	STOCK_COUNT     {"stock_count": 30}             bilangan bulat 0-9999
func canonicalProposedValue(field string, raw json.RawMessage) (json.RawMessage, error) {
	bad := func(msg string) error { return fmt.Errorf("%w: proposed_value %s", ErrValidation, msg) }
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	var out any
	switch field {
	case model.FieldScheduleTimes:
		var v struct {
			Times []string `json:"times"`
		}
		if err := dec.Decode(&v); err != nil {
			return nil, bad(`untuk SCHEDULE_TIMES harus {"times": ["HH:mm", ...]}`)
		}
		if len(v.Times) == 0 || len(v.Times) > maxScheduleTimes {
			return nil, bad(fmt.Sprintf("harus berisi 1-%d jam", maxScheduleTimes))
		}
		for _, t := range v.Times {
			if !localLabelPattern.MatchString(t) {
				return nil, bad(fmt.Sprintf("jam %q harus berformat HH:mm", t))
			}
		}
		slices.Sort(v.Times)
		if len(slices.Compact(slices.Clone(v.Times))) != len(v.Times) {
			return nil, bad("tidak boleh berisi jam yang sama dua kali")
		}
		out = v
	case model.FieldDosageNote:
		var v struct {
			DosageNote *string `json:"dosage_note"`
		}
		if err := dec.Decode(&v); err != nil || v.DosageNote == nil {
			return nil, bad(`untuk DOSAGE_NOTE harus {"dosage_note": "..."}`)
		}
		note := strings.TrimSpace(*v.DosageNote)
		if note == "" || utf8.RuneCountInString(note) > maxDosageNote {
			return nil, bad(fmt.Sprintf("dosage_note harus 1-%d karakter", maxDosageNote))
		}
		v.DosageNote = &note
		out = v
	case model.FieldStockCount:
		var v struct {
			StockCount *int `json:"stock_count"`
		}
		if err := dec.Decode(&v); err != nil || v.StockCount == nil {
			return nil, bad(`untuk STOCK_COUNT harus {"stock_count": <bilangan bulat>}`)
		}
		if *v.StockCount < 0 || *v.StockCount > maxStockCount {
			return nil, bad(fmt.Sprintf("stock_count harus 0-%d", maxStockCount))
		}
		out = v
	default:
		return nil, fmt.Errorf("%w: field tidak diizinkan", ErrValidation)
	}
	if dec.More() {
		return nil, bad("hanya boleh berisi satu objek JSON")
	}
	return json.Marshal(out)
}
