package scheduler

import (
	"app-kita/internal/cache"
	"app-kita/internal/config"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	contactLostThreshold = 12 * time.Hour

	sweepBatch         = 500
	alertMaxAge        = 24 * time.Hour
	syncRequestGrace   = 10 * time.Minute
	doseAlertTTL       = 24 * time.Hour
	contactLostTTL     = 12 * time.Hour
	controlUpcomingTTL = 24 * time.Hour
	controlReferralTTL = 7 * 24 * time.Hour
)

type Sweeper struct {
	db      *gorm.DB
	now     func() time.Time
	locker  cache.Locker
	lockKey string
	lockTTL time.Duration
}

func NewSweeper(db *gorm.DB) *Sweeper {
	return &Sweeper{
		db:     db,
		now:    func() time.Time { return time.Now().UTC() },
		locker: cache.NoopLocker{},
	}
}

// WithLocker memasang distributed lock (mis. Redis SET NX EX) agar hanya 1 instance API
// yang menjalankan sweep dalam satu periode saat backend diskalakan multi-instance.
func (s *Sweeper) WithLocker(l cache.Locker, key string, ttl time.Duration) *Sweeper {
	if l != nil {
		s.locker = l
		s.lockKey = key
		s.lockTTL = ttl
	}
	return s
}

func (s *Sweeper) SetNow(fn func() time.Time) { s.now = fn }

func (s *Sweeper) Tick(ctx context.Context) (int, error) {
	now := s.now()
	policy := config.ActiveMonitoringPolicy()
	enqueued := 0

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		occRepo := repository.NewOccurrenceRepository(tx)
		linkRepo := repository.NewFamilyLinkRepository(tx)
		devRepo := repository.NewDeviceRepository(tx)
		userRepo := repository.NewUserRepository(tx)
		ctrlRepo := repository.NewControlVisitRepository(tx)
		outbox := repository.NewOutboxRepository(tx)

		observersOf := cachedObservers(ctx, linkRepo)
		enqueue := func(item *model.NotificationOutbox) error {
			inserted, err := outbox.Enqueue(ctx, tx, item)
			if inserted {
				enqueued++
			}
			return err
		}

		// --- Bagian 0: pengingat dosis aktif (NORMAL 1x, IMPORTANT maks 6x/10m, URGENT maks 12x/5m) ---
		dueCount, err := repository.DispatchDueReminders(ctx, tx, now, sweepBatch)
		if err != nil {
			return err
		}
		enqueued += dueCount

		candidates, err := occRepo.ClaimOverdue(ctx, now, sweepBatch)
		if err != nil {
			return fmt.Errorf("cari overdue: %w", err)
		}
		var swept, syncRequested, noReport []string
		pinged := map[string]bool{} // satu sync_request per (patient, menit jendela tutup)
		for i := range candidates {
			c := &candidates[i]
			switch c.Status {
			case model.StatusMissed, model.StatusUnreminded, model.StatusNoReport:
			default:
				// Status memakai jam DB. Kalau menurut DB belum lewat jendela (jam aplikasi dan DB
				// sedikit beda), biarkan untuk tick berikutnya.
				continue
			}
			// Ditimbang tanpa dikabarkan: Patient memilih dosis ini tidak dikabarkan (§5.2), app
			// versi lama tidak mencatat delivery_state (§9.4), atau sudah terlalu basi.
			if !c.NotifyObserver || !c.CanReport || c.ClosedAt().Before(now.Add(-alertMaxAge)) {
				swept = append(swept, c.ID)
				continue
			}
			observers, err := observersOf(c.PatientID)
			if err != nil {
				return fmt.Errorf("cari observer occ %s: %w", c.ID, err)
			}
			if len(observers) == 0 {
				// Tidak ada yang perlu dikabari, jadi tidak perlu membangunkan HP Patient.
				swept = append(swept, c.ID)
				continue
			}

			switch {
			case c.Status != model.StatusNoReport: // data segar: boleh menyimpulkan
				for _, obs := range observers {
					if err := enqueue(buildOverdueItem(ctx, c, obs.ObserverID)); err != nil {
						return fmt.Errorf("enqueue overdue occ %s obs %s: %w", c.ID, obs.ObserverID, err)
					}
				}
				swept = append(swept, c.ID)

			case c.LastSyncAt != nil && now.Sub(*c.LastSyncAt) >= policy.LongOfflineSuppressAfter:
				// Rem otomatis: HP Patient sudah mati/offline >= LongOfflineSuppressAfter (24 jam).
				// Jangan spam NO_REPORT di tiap jam minum; cukup ringkasan CONTACT_LOST harian.
				swept = append(swept, c.ID)

			case c.SyncRequestedAt == nil: // data basi: tanya HP dulu
				if key := syncRequestKey(c); !pinged[key] {
					pinged[key] = true
					if err := enqueue(buildSyncRequestItem(c)); err != nil {
						return fmt.Errorf("enqueue sync_request occ %s: %w", c.ID, err)
					}
				}
				syncRequested = append(syncRequested, c.ID)

			case !now.Before(c.SyncRequestedAt.Add(syncRequestGrace)): // HP tidak menjawab
				for _, obs := range observers {
					if obs.MutedWhileOffline {
						continue
					}
					if err := enqueue(buildNoReportItem(ctx, c, obs.ObserverID)); err != nil {
						return fmt.Errorf("enqueue no_report occ %s obs %s: %w", c.ID, obs.ObserverID, err)
					}
				}
				noReport = append(noReport, c.ID)
			}
			// Selain itu: sync_request sudah dikirim, masih menunggu jawaban HP.
		}
		if err := occRepo.MarkSwept(ctx, swept, now); err != nil {
			return fmt.Errorf("tandai swept: %w", err)
		}
		if err := occRepo.MarkSyncRequested(ctx, syncRequested, now); err != nil {
			return fmt.Errorf("tandai sync_requested: %w", err)
		}
		if err := occRepo.MarkNoReport(ctx, noReport, now); err != nil {
			return fmt.Errorf("tandai no_report: %w", err)
		}

		// --- Bagian 2: data susulan untuk dosis yang sudah dikabarkan "belum ada kabar" ---
		awaiting, err := occRepo.ClaimAwaitingReport(ctx, sweepBatch)
		if err != nil {
			return fmt.Errorf("cari yang menunggu kabar: %w", err)
		}
		var settled []string
		for i := range awaiting {
			c := &awaiting[i]
			if !c.NotifyObserver || c.ClosedAt().Before(now.Add(-alertMaxAge)) {
				// Susulan sudah basi; HP yang diam lama sudah dikabarkan lewat CONTACT_LOST.
				settled = append(settled, c.ID)
				continue
			}
			if c.Status == model.StatusNoReport {
				continue // HP masih belum mengirim kabar
			}
			observers, err := observersOf(c.PatientID)
			if err != nil {
				return fmt.Errorf("cari observer occ %s: %w", c.ID, err)
			}
			for _, obs := range observers {
				if err := enqueue(buildLateReportItem(ctx, c, obs.ObserverID)); err != nil {
					return fmt.Errorf("enqueue late_report occ %s obs %s: %w", c.ID, obs.ObserverID, err)
				}
			}
			settled = append(settled, c.ID)
		}
		if err := occRepo.MarkSwept(ctx, settled, now); err != nil {
			return fmt.Errorf("tandai swept (susulan): %w", err)
		}

		// --- Bagian 3: device diam -> CONTACT_LOST per Observer ---
		stale, err := devRepo.FindStaleDevices(ctx, now.Add(-policy.ContactLostAfter))
		if err != nil {
			return fmt.Errorf("cari device diam: %w", err)
		}
		for i := range stale {
			dev := &stale[i]
			observers, err := observersOf(dev.UserID)
			if err != nil {
				return fmt.Errorf("cari observer device %s: %w", dev.ID, err)
			}
			if len(observers) == 0 {
				continue
			}
			name, err := userRepo.DisplayName(ctx, dev.UserID)
			if err != nil {
				return fmt.Errorf("nama patient device %s: %w", dev.ID, err)
			}
			for _, obs := range observers {
				// Jika Observer sudah menekan "Jeda sampai aktif", diamkan juga CONTACT_LOST harian.
				if obs.MutedWhileOffline {
					continue
				}
				if err := enqueue(buildContactLostItem(ctx, dev, name, obs.ObserverID, now, policy)); err != nil {
					return fmt.Errorf("enqueue contact_lost dev %s obs %s: %w", dev.ID, obs.ObserverID, err)
				}
			}
		}

		// --- Bagian 4: pengingat jadwal kontrol dokter & daftar antrean ke keluarga ---
		if err := sweepControlVisits(ctx, ctrlRepo, observersOf, enqueue, now, policy); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if enqueued > 0 {
		notifier.WakeOutbox()
	}
	return enqueued, nil
}

// cachedObservers: satu query family_links per patient per tick, walau patient itu punya banyak
// occurrence overdue. Membawa status `MutedWhileOffline` per Observer.
func cachedObservers(ctx context.Context, links repository.FamilyLinkRepository) func(patientID string) ([]model.ActiveObserver, error) {
	cache := map[string][]model.ActiveObserver{}
	return func(patientID string) ([]model.ActiveObserver, error) {
		if list, ok := cache[patientID]; ok {
			return list, nil
		}
		list, err := links.FindActiveObservers(ctx, patientID)
		if err != nil {
			return nil, err
		}
		cache[patientID] = list
		return list, nil
	}
}

// Teks semua notifikasi ke keluarga diambil dari notification_templates (notifier.Render), bukan
// ditulis di sini. Judul selalu diawali nama Patient: Observer bisa memantau lebih dari satu orang.

// doseVars: placeholder template dosis.
func doseVars(c *model.SweepCandidate) notifier.Vars {
	return notifier.Vars{
		"patient_name": nameOrDefault(c.PatientName),
		"item_label":   labelOrDefault(c.ItemLabel),
		"local_label":  c.LocalLabel,
	}
}

// alertData: data FCM bersama untuk notifikasi dosis ke keluarga. priority + channel dipakai app
// (dan sistem Android saat app di background) untuk memilih channel yang lebih keras untuk URGENT.
func alertData(c *model.SweepCandidate, typ string) map[string]string {
	priority := priorityOrDefault(c.Priority)
	return map[string]string{
		notifier.DataKeyOccurrenceID: c.ID,
		"patient_id":                 c.PatientID,
		"type":                       typ,
		notifier.DataKeyPriority:     priority,
		notifier.DataKeyChannel:      model.AlertChannel(priority),
		notifier.DataKeyRoute:        notifier.RouteObserved(c.PatientID),
	}
}

// buildOverdueItem membentuk notifikasi untuk Observer tentang satu dosis overdue. Pesan
// membedakan MISSED (alarm tampil, tidak ditandai) dari UNREMINDED (alarm gagal tampil) -- §9.4.
// UNREMINDED eksplisit menyebut HP-nya, bukan orangnya. Obat URGENT memakai varian ".urgent".
func buildOverdueItem(ctx context.Context, c *model.SweepCandidate, observerID string) *model.NotificationOutbox {
	key := model.TplDoseMissed
	if c.Status == model.StatusUnreminded {
		key = model.TplDoseUnreminded
	}
	msg := notifier.RenderForPriority(ctx, key, c.Priority, doseVars(c))
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		// dedupe per (occurrence, observer, jenis) -- §14.10.
		DedupeKey: c.ID + ":" + observerID + ":" + c.Status,
		Payload: model.NotifPayload{
			Title:      msg.Title,
			Body:       msg.Body,
			Data:       alertData(c, c.Status),
			TTLSeconds: int(doseAlertTTL / time.Second),
		},
	}
}

// syncRequestKey: dosis yang jendelanya tutup di menit yang sama (mis. tiga obat jam 07:00)
// cukup membangunkan HP sekali. Dosis dengan jam lain mendapat permintaan sendiri, karena jawaban
// HP sebelumnya belum mencakup jendela yang tutup belakangan.
func syncRequestKey(c *model.SweepCandidate) string {
	return "sync_request:" + c.PatientID + ":" + c.ClosedAt().UTC().Format("200601021504")
}

// buildSyncRequestItem: data message ke HP Patient (tidak tampil). App wajib langsung POST /sync,
// walau tidak ada perubahan -- sync kosong pun membuktikan datanya segar (users.last_sync_at).
func buildSyncRequestItem(c *model.SweepCandidate) *model.NotificationOutbox {
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: c.PatientID,
		DedupeKey:    syncRequestKey(c),
		Payload: model.NotifPayload{
			Data: map[string]string{
				"type":   model.NotifSyncRequest,
				"reason": "dose_window_closed",
			},
			TTLSeconds: int(syncRequestGrace / time.Second),
		},
	}
}

// buildNoReportItem: jendela tutup, HP tidak menjawab. Bukan tuduhan dan bukan "gagal": server
// memang belum tahu (§9.4, P2). last_sync_at dikirim lewat data supaya klien memformatnya di zona
// Observer.
func buildNoReportItem(ctx context.Context, c *model.SweepCandidate, observerID string) *model.NotificationOutbox {
	msg := notifier.RenderForPriority(ctx, model.TplDoseNoReport, c.Priority, doseVars(c))
	data := alertData(c, model.NotifNoReport)
	if c.LastSyncAt != nil {
		data["last_sync_at"] = c.LastSyncAt.UTC().Format(time.RFC3339)
	}
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		DedupeKey:    c.ID + ":" + observerID + ":" + model.NotifNoReport,
		Payload: model.NotifPayload{
			Title:      msg.Title,
			Body:       msg.Body,
			Data:       data,
			TTLSeconds: int(doseAlertTTL / time.Second),
		},
	}
}

// lateReportKeys: kabar susulan setelah NO_REPORT, satu template per status sebenarnya.
var lateReportKeys = map[string]string{
	model.StatusTaken:      model.TplDoseLateReportTaken,
	model.StatusSkipped:    model.TplDoseLateReportSkipped,
	model.StatusMissed:     model.TplDoseLateReportMissed,
	model.StatusUnreminded: model.TplDoseLateReportUnreminded,
}

// buildLateReportItem: kabar susulan setelah NO_REPORT, berisi status sebenarnya.
func buildLateReportItem(ctx context.Context, c *model.SweepCandidate, observerID string) *model.NotificationOutbox {
	key, ok := lateReportKeys[c.Status]
	if !ok {
		key = model.TplDoseLateReportUnreminded
	}
	msg := notifier.RenderForPriority(ctx, key, c.Priority, doseVars(c))
	data := alertData(c, model.NotifLateReport)
	data["status"] = c.Status
	if c.ActedAt != nil {
		data["acted_at"] = c.ActedAt.UTC().Format(time.RFC3339)
	}
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		DedupeKey:    c.ID + ":" + observerID + ":" + model.NotifLateReport,
		Payload: model.NotifPayload{
			Title:      msg.Title,
			Body:       msg.Body,
			Data:       data,
			TTLSeconds: int(doseAlertTTL / time.Second),
		},
	}
}

func buildContactLostItem(ctx context.Context, dev *model.Device, patientName, observerID string, now time.Time, policy config.MonitoringPolicy) *model.NotificationOutbox {
	day := now.Format("2006-01-02")
	msg := notifier.Render(ctx, model.TplDeviceContactLost, notifier.Vars{"patient_name": nameOrDefault(patientName)})
	data := map[string]string{
		"device_id":              dev.ID,
		"patient_id":             dev.UserID,
		"last_seen_at":           dev.LastSeenAt.UTC().Format(time.RFC3339),
		"type":                   model.ContactLost,
		notifier.DataKeyPriority: model.PriorityNormal,
		notifier.DataKeyChannel:  model.AndroidChannelFamilyAlert,
		notifier.DataKeyRoute:    notifier.RouteObserved(dev.UserID),
	}
	offlineDur := now.Sub(dev.LastSeenAt)
	if offlineDur >= policy.SuggestPauseAfter {
		data["suggest_pause"] = "1"
		data["pause_action_label"] = "Jeda sampai aktif"
		data["offline_hours"] = strconv.Itoa(int(offlineDur.Hours()))
		data[notifier.DataKeyDialog] = "1"
		data[notifier.DataKeyDialogMode] = notifier.DialogModeInfo
		data[notifier.DataKeyDialogBadge] = "HP tidak aktif"
		data[notifier.DataKeyDialogTone] = "warning"
		data[notifier.DataKeyDialogIcon] = "warning"
		data[notifier.DataKeyDialogAction] = "Cek status"
	}
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		DedupeKey:    "contact_lost:" + dev.ID + ":" + observerID + ":" + day,
		Payload: model.NotifPayload{
			Title: msg.Title,
			Body:  msg.Body,
			// Jam terakhir terlihat dikirim lewat data supaya klien memformatnya di zona Observer.
			Data:       data,
			TTLSeconds: int(contactLostTTL / time.Second),
		},
	}
}

func nameOrDefault(name string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	return "keluarga kamu"
}

// labelOrDefault: public_label opsional; tanpa label, keluarga cukup membaca "obat".
func labelOrDefault(label string) string {
	if label = strings.TrimSpace(label); label != "" {
		return label
	}
	return "obat"
}

func priorityOrDefault(p string) string {
	if p == "" {
		return model.PriorityNormal
	}
	return p
}

func controlLabelOrDefault(label *string) string {
	if label != nil && strings.TrimSpace(*label) != "" {
		return strings.TrimSpace(*label)
	}
	return "kontrol rutin"
}

func sweepControlVisits(
	ctx context.Context,
	ctrlRepo repository.ControlVisitRepository,
	observersOf func(patientID string) ([]model.ActiveObserver, error),
	enqueue func(*model.NotificationOutbox) error,
	now time.Time,
	policy config.MonitoringPolicy,
) error {
	isLongOffline := func(lastSync *time.Time) bool {
		return lastSync != nil && now.Sub(*lastSync) >= policy.LongOfflineSuppressAfter
	}
	isOfflineStale := func(lastSync *time.Time) bool {
		return lastSync != nil && now.Sub(*lastSync) >= policy.ContactLostAfter
	}

	// 4a. Daftar antrean (H-15 menit sebelum ticket_open_at)
	warRows, err := ctrlRepo.FindDueWarTickets(ctx, now, now.Add(15*time.Minute))
	if err != nil {
		return fmt.Errorf("cari war ticket kontrol: %w", err)
	}
	for i := range warRows {
		c := &warRows[i]
		if c.TicketOpenAt == nil || isLongOffline(c.LastSyncAt) {
			continue
		}
		observers, err := observersOf(c.PatientID)
		if err != nil {
			return fmt.Errorf("cari observer kontrol %s: %w", c.ID, err)
		}
		localTime := c.TicketOpenAt.UTC().Format("15:04")
		if c.TicketOpenLabel != nil && *c.TicketOpenLabel != "" {
			localTime = *c.TicketOpenLabel
		}
		msg := notifier.Render(ctx, model.TplControlWarTicket, notifier.Vars{
			"patient_name":  nameOrDefault(c.PatientName),
			"control_label": controlLabelOrDefault(c.PublicLabel),
			"local_label":   localTime,
		})
		for _, obs := range observers {
			if obs.MutedWhileOffline && isOfflineStale(c.LastSyncAt) {
				continue
			}
			obsID := obs.ObserverID
			item := &model.NotificationOutbox{
				ID:           uuid.Must(uuid.NewV7()).String(),
				TargetUserID: obsID,
				DedupeKey:    fmt.Sprintf("ctrl_war:%s:%s:%d", c.ID, obsID, c.TicketOpenAt.UTC().Unix()),
				Payload: model.NotifPayload{
					Title: msg.Title,
					Body:  msg.Body,
					Data: notifier.WithTemplateDialog(msg, map[string]string{
						"type":                   "control_war_ticket",
						"control_id":             c.ID,
						"patient_id":             c.PatientID,
						"refresh":                "observed_today",
						notifier.DataKeyChannel:  model.AndroidChannelFamilyAlert,
						notifier.DataKeyRoute:    notifier.RouteObserved(c.PatientID),
						notifier.DataKeyPriority: model.PriorityImportant,
					}),
					TTLSeconds: 1800,
				},
			}
			if err := enqueue(item); err != nil {
				return fmt.Errorf("enqueue control war_ticket %s: %w", c.ID, err)
			}
		}
	}

	// 4b. Pengingat H-1 (20..26 jam sebelum scheduled_at)
	upRows, err := ctrlRepo.FindUpcomingTomorrow(ctx, now.Add(20*time.Hour), now.Add(26*time.Hour))
	if err != nil {
		return fmt.Errorf("cari kontrol besok: %w", err)
	}
	for i := range upRows {
		c := &upRows[i]
		if c.ScheduledAt == nil || isLongOffline(c.LastSyncAt) {
			continue
		}
		observers, err := observersOf(c.PatientID)
		if err != nil {
			return fmt.Errorf("cari observer kontrol besok %s: %w", c.ID, err)
		}
		localDate := c.ScheduledAt.UTC().Format("2006-01-02")
		if c.ScheduledLocalDate != nil && *c.ScheduledLocalDate != "" {
			localDate = *c.ScheduledLocalDate
		}
		localTime := c.ScheduledAt.UTC().Format("15:04")
		if c.ScheduledLocalLabel != nil && *c.ScheduledLocalLabel != "" {
			localTime = *c.ScheduledLocalLabel
		}
		msg := notifier.Render(ctx, model.TplControlUpcoming, notifier.Vars{
			"patient_name":  nameOrDefault(c.PatientName),
			"control_label": controlLabelOrDefault(c.PublicLabel),
			"local_date":    localDate,
			"local_label":   localTime,
		})
		for _, obs := range observers {
			if obs.MutedWhileOffline && isOfflineStale(c.LastSyncAt) {
				continue
			}
			obsID := obs.ObserverID
			item := &model.NotificationOutbox{
				ID:           uuid.Must(uuid.NewV7()).String(),
				TargetUserID: obsID,
				DedupeKey:    fmt.Sprintf("ctrl_up:%s:%s:%s", c.ID, obsID, localDate),
				Payload: model.NotifPayload{
					Title: msg.Title,
					Body:  msg.Body,
					Data: notifier.WithTemplateDialog(msg, map[string]string{
						"type":                   "control_upcoming",
						"control_id":             c.ID,
						"patient_id":             c.PatientID,
						"refresh":                "observed_today",
						notifier.DataKeyChannel:  model.AndroidChannelFamilyAlert,
						notifier.DataKeyRoute:    notifier.RouteObserved(c.PatientID),
						notifier.DataKeyPriority: model.PriorityNormal,
					}),
					TTLSeconds: int(controlUpcomingTTL / time.Second),
				},
			}
			if err := enqueue(item); err != nil {
				return fmt.Errorf("enqueue control upcoming %s: %w", c.ID, err)
			}
		}
	}

	// 4c. Rujukan BPJS segera berakhir (dalam 14 hari ke depan)
	todayStr := now.UTC().Format("2006-01-02")
	horizonStr := now.UTC().AddDate(0, 0, 14).Format("2006-01-02")
	refRows, err := ctrlRepo.FindExpiringReferrals(ctx, todayStr, horizonStr)
	if err != nil {
		return fmt.Errorf("cari rujukan berakhir: %w", err)
	}
	for i := range refRows {
		c := &refRows[i]
		if c.ReferralExpiresDate == nil || *c.ReferralExpiresDate == "" || isLongOffline(c.LastSyncAt) {
			continue
		}
		observers, err := observersOf(c.PatientID)
		if err != nil {
			return fmt.Errorf("cari observer rujukan %s: %w", c.ID, err)
		}
		msg := notifier.Render(ctx, model.TplControlReferralExpiring, notifier.Vars{
			"patient_name":  nameOrDefault(c.PatientName),
			"control_label": controlLabelOrDefault(c.PublicLabel),
			"referral_date": *c.ReferralExpiresDate,
		})
		for _, obs := range observers {
			if obs.MutedWhileOffline && isOfflineStale(c.LastSyncAt) {
				continue
			}
			obsID := obs.ObserverID
			item := &model.NotificationOutbox{
				ID:           uuid.Must(uuid.NewV7()).String(),
				TargetUserID: obsID,
				DedupeKey:    fmt.Sprintf("ctrl_ref:%s:%s:%s", c.ID, obsID, *c.ReferralExpiresDate),
				Payload: model.NotifPayload{
					Title: msg.Title,
					Body:  msg.Body,
					Data: notifier.WithTemplateDialog(msg, map[string]string{
						"type":                   "control_referral_expiring",
						"control_id":             c.ID,
						"patient_id":             c.PatientID,
						"refresh":                "observed_today",
						notifier.DataKeyChannel:  model.AndroidChannelFamilyAlert,
						notifier.DataKeyRoute:    notifier.RouteObserved(c.PatientID),
						notifier.DataKeyPriority: model.PriorityImportant,
					}),
					TTLSeconds: int(controlReferralTTL / time.Second),
				},
			}
			if err := enqueue(item); err != nil {
				return fmt.Errorf("enqueue control referral %s: %w", c.ID, err)
			}
		}
	}
	return nil
}

// TickLocked mencoba mengambil distributed lock sebelum menjalankan Tick. Jika instance lain
// sedang memegang lock, panggilan ini dilewati tanpa error (acquired=false).
func (s *Sweeper) TickLocked(ctx context.Context) (int, bool, error) {
	if s.locker != nil && s.lockKey != "" && s.lockTTL > 0 {
		release, ok, err := s.locker.Acquire(ctx, s.lockKey, s.lockTTL)
		if err != nil {
			slog.Warn("sweeper: gagal ambil distributed lock, lanjut fail-open", "key", s.lockKey, "err", err)
		} else if !ok {
			return 0, false, nil
		} else {
			defer release(context.Background())
		}
	}
	n, err := s.Tick(ctx)
	return n, true, err
}

func (s *Sweeper) Start(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, ran, err := s.TickLocked(ctx)
			if err != nil {
				slog.Error("sweeper tick gagal", "err", err)
				continue
			}
			if ran && n > 0 {
				slog.Info("sweeper menulis notifikasi ke outbox", "jumlah", n)
			}
		}
	}
}
