package service

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	// Batas ukuran satu batch. Unggah awal (§14.6) untuk 5 obat x 3 dosis x 44 hari = 660
	// occurrence, jadi 1000 masih longgar; lebih dari itu klien wajib memecah batch.
	maxSyncItems         = 500
	maxSyncOccurrences   = 1000
	maxSyncControlVisits = 100

	maxPublicLabel = 100
	maxWindowMin   = 24 * 60

	// horizon_until di luar ini hampir pasti bug klien (PRD memakai 14 hari). Horizon yang terlalu
	// jauh membuat sweeper menyimpulkan tentang jadwal yang belum pernah naik (§9.4).
	maxHorizonAhead = 60 * 24 * time.Hour
)

var (
	localLabelPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	isoDatePattern    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// ErrDeviceInactive: akun ini aktif di HP lain; HP ini harus "dipindahkan" dulu (§12.4).
var ErrDeviceInactive = errors.New("device ini tidak aktif untuk akun ini; pindahkan pengingat ke HP ini dulu")

type SyncService interface {
	Sync(ctx context.Context, patientID, deviceID string, req model.SyncRequest) (model.SyncResponse, error)
}

type syncService struct {
	repo  repository.SyncRepository
	links repository.FamilyLinkRepository
	now   func() time.Time
}

func NewSyncService(repo repository.SyncRepository) SyncService {
	return &syncService{repo: repo, now: func() time.Time { return time.Now().UTC() }}
}

// NewSyncServiceWithLinks membangunkan layar Observer yang sedang terbuka lewat data message
// senyap saat Patient menyinkronkan perubahan obat/dosis.
func NewSyncServiceWithLinks(repo repository.SyncRepository, links repository.FamilyLinkRepository) SyncService {
	return &syncService{repo: repo, links: links, now: func() time.Time { return time.Now().UTC() }}
}

// patientID dan deviceID WAJIB dari token (handler ambil dari CurrentUser), bukan dari body --
// pola sama dengan DeviceService.Register, mencegah IDOR.
func (s *syncService) Sync(ctx context.Context, patientID, deviceID string, req model.SyncRequest) (model.SyncResponse, error) {
	now := s.now()
	if err := validateSync(req, now); err != nil {
		return model.SyncResponse{}, err
	}

	result, err := s.repo.Sync(ctx, repository.SyncInput{
		PatientID:             patientID,
		DeviceID:              deviceID,
		Now:                   now,
		HorizonUntil:          req.HorizonUntil,
		Items:                 req.Items,
		Occurrences:           req.Occurrences,
		ControlVisits:         req.ControlVisits,
		ActiveItemIDs:         req.ActiveItemIDs,
		ActiveControlVisitIDs: req.ActiveControlVisitIDs,
	})
	if errors.Is(err, repository.ErrDeviceInactive) {
		return model.SyncResponse{}, ErrDeviceInactive
	}
	if err != nil {
		return model.SyncResponse{}, err
	}

	if s.links != nil {
		s.notifyAndInvalidateObservers(ctx, patientID, result)
	} else {
		cache.InvalidateFamilyPatient(ctx, patientID)
		if result.EnqueuedOutbox > 0 {
			notifier.WakeOutbox()
		}
	}

	rejected := result.Rejected
	if rejected == nil {
		rejected = []string{}
	}
	return model.SyncResponse{Accepted: result.Accepted, Rejected: rejected}, nil
}

func (s *syncService) notifyAndInvalidateObservers(ctx context.Context, patientID string, result repository.SyncResult) {
	observerIDs, err := s.links.FindActiveObserverIDs(ctx, patientID)
	if err != nil {
		slog.Warn("sync notifyAndInvalidateObservers gagal baca observer", "patient_id", patientID, "err", err)
		cache.InvalidateFamilyPatient(ctx, patientID)
		if result.EnqueuedOutbox > 0 {
			notifier.WakeOutbox()
		}
		return
	}
	// Selalu invalidasi cache keluarga & riwayat patient (termasuk heartbeat karena last_sync_at berubah).
	cache.InvalidateFamilyPatient(ctx, patientID, observerIDs...)
	enqueued := result.EnqueuedOutbox > 0
	if len(observerIDs) == 0 {
		if enqueued {
			notifier.WakeOutbox()
		}
		return
	}

	for _, d := range result.Dismissed {
		for _, obsID := range observerIDs {
			item := notifier.BuildDoseDismissItem(patientID, d.OccurrenceID, obsID, d.Reason)
			if err := s.links.EnqueueOutbox(ctx, item); err != nil {
				slog.Warn("sync notifyAndInvalidateObservers gagal enqueue dismiss", "observer_id", obsID, "err", err)
				continue
			}
			enqueued = true
		}
	}

	// `dose_due` dan `dose_dismiss` sudah membawa refresh=observed_today; kirim `observed_sync`
	// hanya jika sync membawa perubahan lain (atau mereset mute offline / memangkas orphan) tanpa push dosis aktif/dismiss.
	if (result.Accepted > 0 || result.Pruned || result.OfflineMuteReset) && result.EnqueuedOutbox == 0 && len(result.Dismissed) == 0 {
		for _, obsID := range observerIDs {
			if err := s.links.EnqueueOutbox(ctx, &model.NotificationOutbox{
				ID:           newID(),
				TargetUserID: obsID,
				DedupeKey:    "obs_sync:" + obsID + ":" + patientID + ":" + newID(),
				Payload: model.NotifPayload{
					Data: map[string]string{
						"type":       "observed_sync",
						"patient_id": patientID,
						"refresh":    "observed_today",
					},
					TTLSeconds: 120,
				},
			}); err != nil {
				slog.Warn("sync notifyActiveObservers gagal enqueue", "observer_id", obsID, "err", err)
				continue
			}
			enqueued = true
		}
	}
	if enqueued {
		notifier.WakeOutbox()
	}
}

// validateSync menolak batch yang pasti akan ditolak DB, sebelum transaksi dibuka. Hasilnya 400
// yang menyebut baris mana yang rusak, bukan 500 dari pelanggaran CHECK constraint (§14.9:
// satu baris rusak tetap membatalkan seluruh batch).
func validateSync(req model.SyncRequest, now time.Time) error {
	if req.HorizonUntil.Before(now) {
		return fmt.Errorf("%w: horizon_until tidak boleh di masa lalu", ErrValidation)
	}
	if req.HorizonUntil.After(now.Add(maxHorizonAhead)) {
		return fmt.Errorf("%w: horizon_until maksimal %d hari ke depan", ErrValidation, int(maxHorizonAhead.Hours()/24))
	}
	if len(req.Items) > maxSyncItems || len(req.Occurrences) > maxSyncOccurrences || len(req.ControlVisits) > maxSyncControlVisits {
		return fmt.Errorf("%w: satu batch maksimal %d item, %d occurrence, dan %d jadwal kontrol, pecah jadi beberapa request",
			ErrValidation, maxSyncItems, maxSyncOccurrences, maxSyncControlVisits)
	}

	if req.ActiveItemIDs != nil {
		if len(*req.ActiveItemIDs) > maxSyncItems {
			return fmt.Errorf("%w: active_item_ids maksimal %d", ErrValidation, maxSyncItems)
		}
		for i, id := range *req.ActiveItemIDs {
			if !isUUID(id) {
				return fmt.Errorf("%w: active_item_ids[%d] harus UUID", ErrValidation, i)
			}
		}
	}

	if req.ActiveControlVisitIDs != nil {
		if len(*req.ActiveControlVisitIDs) > maxSyncControlVisits {
			return fmt.Errorf("%w: active_control_visit_ids maksimal %d", ErrValidation, maxSyncControlVisits)
		}
		for i, id := range *req.ActiveControlVisitIDs {
			if !isUUID(id) {
				return fmt.Errorf("%w: active_control_visit_ids[%d] harus UUID", ErrValidation, i)
			}
		}
	}

	for i, it := range req.Items {
		bad := func(reason string) error {
			return fmt.Errorf("%w: items[%d] (%s): %s", ErrValidation, i, it.ID, reason)
		}
		if !isUUID(it.ID) {
			return bad("id harus UUID")
		}
		if it.PublicLabel != nil && utf8.RuneCountInString(*it.PublicLabel) > maxPublicLabel {
			return bad(fmt.Sprintf("public_label maksimal %d karakter", maxPublicLabel))
		}
		if it.Priority != nil && !oneOf(*it.Priority, model.PriorityNormal, model.PriorityImportant, model.PriorityUrgent) {
			return bad("priority harus NORMAL, IMPORTANT, atau URGENT")
		}
		if err := validateCipherField(it.KeyVersion, it.EncryptedPayload, model.MaxItemCipherBytes, "encrypted_payload"); err != nil {
			return bad(err.Error())
		}
	}

	for i, o := range req.Occurrences {
		bad := func(reason string) error {
			return fmt.Errorf("%w: occurrences[%d] (%s): %s", ErrValidation, i, o.ID, reason)
		}
		switch {
		case !isUUID(o.ID):
			return bad("id harus UUID")
		case !isUUID(o.ItemID):
			return bad("item_id harus UUID")
		case o.DueAt.IsZero():
			return bad("due_at wajib diisi")
		case time.Time(o.LocalDate).IsZero():
			return bad("local_date wajib diisi")
		case !localLabelPattern.MatchString(o.LocalLabel):
			return bad(`local_label harus berformat "HH:mm"`)
		case o.WindowMin < 1 || o.WindowMin > maxWindowMin:
			return bad(fmt.Sprintf("window_min harus 1-%d", maxWindowMin))
		case !oneOf(o.DeliveryState, model.DeliveryUnknown, model.DeliveryShown, model.DeliverySuppressed):
			return bad("delivery_state harus UNKNOWN, SHOWN, atau SUPPRESSED")
		case !oneOf(o.Outcome, model.OutcomeNone, model.OutcomeTaken, model.OutcomeSkipped, model.OutcomeSnoozed):
			return bad("outcome harus NONE, TAKEN, SKIPPED, atau SNOOZED")
		case o.ClientRev < 0:
			return bad("client_rev tidak boleh negatif")
		}
	}

	for i, c := range req.ControlVisits {
		bad := func(reason string) error {
			return fmt.Errorf("%w: control_visits[%d] (%s): %s", ErrValidation, i, c.ID, reason)
		}
		switch {
		case !isUUID(c.ID):
			return bad("id harus UUID")
		case c.PublicLabel != nil && utf8.RuneCountInString(*c.PublicLabel) > 80:
			return bad("public_label maksimal 80 karakter")
		case !oneOf(c.Status, model.ControlWaitingTicket, model.ControlScheduled, model.ControlInProgress, model.ControlCompleted, model.ControlCancelled):
			return bad("status tidak dikenal")
		case c.TargetDate != nil && !isoDatePattern.MatchString(*c.TargetDate):
			return bad(`target_date harus "YYYY-MM-DD"`)
		case c.TicketOpenLabel != nil && !localLabelPattern.MatchString(*c.TicketOpenLabel):
			return bad(`ticket_open_label harus "HH:mm"`)
		case c.ScheduledLocalDate != nil && !isoDatePattern.MatchString(*c.ScheduledLocalDate):
			return bad(`scheduled_local_date harus "YYYY-MM-DD"`)
		case c.ScheduledLocalLabel != nil && !localLabelPattern.MatchString(*c.ScheduledLocalLabel):
			return bad(`scheduled_local_label harus "HH:mm"`)
		case c.ReferralExpiresDate != nil && !isoDatePattern.MatchString(*c.ReferralExpiresDate):
			return bad(`referral_expires_date harus "YYYY-MM-DD"`)
		case c.ClientRev < 1:
			return bad("client_rev minimal 1")
		}
		if err := validateCipherField(c.KeyVersion, c.EncryptedPayload, model.MaxControlCipherBytes, "encrypted_payload"); err != nil {
			return bad(err.Error())
		}
		if err := validateCipherField(c.KeyVersion, c.EncryptedNotesPayload, model.MaxControlCipherBytes, "encrypted_notes_payload"); err != nil {
			return bad(err.Error())
		}
	}
	return nil
}

func validateCipherField(keyVersion *int, payload []byte, maxBytes int, field string) error {
	if len(payload) > 0 && keyVersion == nil {
		return fmt.Errorf("%s memerlukan key_version", field)
	}
	if keyVersion != nil && (*keyVersion < 1 || *keyVersion > 1_000_000) {
		return errors.New("key_version harus >= 1")
	}
	if len(payload) > maxBytes {
		return fmt.Errorf("%s maksimal %d byte", field, maxBytes)
	}
	return nil
}

func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}
