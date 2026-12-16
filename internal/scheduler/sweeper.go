package scheduler

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	contactLostThreshold = 12 * time.Hour

	sweepBatch       = 500
	alertMaxAge      = 24 * time.Hour
	syncRequestGrace = 10 * time.Minute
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
	enqueued := 0

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		occRepo := repository.NewOccurrenceRepository(tx)
		linkRepo := repository.NewFamilyLinkRepository(tx)
		devRepo := repository.NewDeviceRepository(tx)
		userRepo := repository.NewUserRepository(tx)
		outbox := repository.NewOutboxRepository(tx)

		observersOf := cachedObservers(ctx, linkRepo)
		enqueue := func(item *model.NotificationOutbox) error {
			inserted, err := outbox.Enqueue(ctx, tx, item)
			if inserted {
				enqueued++
			}
			return err
		}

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
				for _, observerID := range observers {
					if err := enqueue(buildOverdueItem(ctx, c, observerID)); err != nil {
						return fmt.Errorf("enqueue overdue occ %s obs %s: %w", c.ID, observerID, err)
					}
				}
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
				for _, observerID := range observers {
					if err := enqueue(buildNoReportItem(ctx, c, observerID)); err != nil {
						return fmt.Errorf("enqueue no_report occ %s obs %s: %w", c.ID, observerID, err)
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
			for _, observerID := range observers {
				if err := enqueue(buildLateReportItem(ctx, c, observerID)); err != nil {
					return fmt.Errorf("enqueue late_report occ %s obs %s: %w", c.ID, observerID, err)
				}
			}
			settled = append(settled, c.ID)
		}
		if err := occRepo.MarkSwept(ctx, settled, now); err != nil {
			return fmt.Errorf("tandai swept (susulan): %w", err)
		}

		// --- Bagian 3: device diam -> CONTACT_LOST per Observer ---
		stale, err := devRepo.FindStaleDevices(ctx, now.Add(-contactLostThreshold))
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
			for _, observerID := range observers {
				if err := enqueue(buildContactLostItem(ctx, dev, name, observerID, now)); err != nil {
					return fmt.Errorf("enqueue contact_lost dev %s obs %s: %w", dev.ID, observerID, err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return enqueued, nil
}

// cachedObservers: satu query family_links per patient per tick, walau patient itu punya banyak
// occurrence overdue.
func cachedObservers(ctx context.Context, links repository.FamilyLinkRepository) func(patientID string) ([]string, error) {
	cache := map[string][]string{}
	return func(patientID string) ([]string, error) {
		if ids, ok := cache[patientID]; ok {
			return ids, nil
		}
		ids, err := links.FindActiveObserverIDs(ctx, patientID)
		if err != nil {
			return nil, err
		}
		cache[patientID] = ids
		return ids, nil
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
			Title: msg.Title,
			Body:  msg.Body,
			Data:  alertData(c, c.Status),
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
			Title: msg.Title,
			Body:  msg.Body,
			Data:  data,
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
			Title: msg.Title,
			Body:  msg.Body,
			Data:  data,
		},
	}
}

func buildContactLostItem(ctx context.Context, dev *model.Device, patientName, observerID string, now time.Time) *model.NotificationOutbox {
	day := now.Format("2006-01-02")
	msg := notifier.Render(ctx, model.TplDeviceContactLost, notifier.Vars{"patient_name": nameOrDefault(patientName)})
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		DedupeKey:    "contact_lost:" + dev.ID + ":" + observerID + ":" + day,
		Payload: model.NotifPayload{
			Title: msg.Title,
			Body:  msg.Body,
			// Jam terakhir terlihat dikirim lewat data supaya klien memformatnya di zona Observer.
			Data: map[string]string{
				"device_id":              dev.ID,
				"patient_id":             dev.UserID,
				"last_seen_at":           dev.LastSeenAt.UTC().Format(time.RFC3339),
				"type":                   model.ContactLost,
				notifier.DataKeyPriority: model.PriorityNormal,
				notifier.DataKeyChannel:  model.AndroidChannelFamilyAlert,
				notifier.DataKeyRoute:    notifier.RouteObserved(dev.UserID),
			},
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
