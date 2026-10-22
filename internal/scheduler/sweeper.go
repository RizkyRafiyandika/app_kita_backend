package scheduler

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	contactLostThreshold = 12 * time.Hour

	// sweepBatch: occurrence maksimal yang ditimbang per tick. Sisa antrean diambil tick
	// berikutnya (60 detik), jadi unggah awal 30 hari ke belakang tidak membuat satu transaksi
	// raksasa.
	sweepBatch = 500

	// alertMaxAge: dosis yang jendelanya tutup lebih lama dari ini tetap ditimbang (swept_at
	// diisi) tapi TIDAK dikabarkan. Contoh: unggah awal membawa riwayat 30 hari ke belakang
	// (§14.6); keluarga tidak boleh dibanjiri 90 notifikasi tentang bulan lalu.
	alertMaxAge = 24 * time.Hour
)

type Sweeper struct {
	db  *gorm.DB
	now func() time.Time
}

func NewSweeper(db *gorm.DB) *Sweeper {
	return &Sweeper{
		db:  db,
		now: func() time.Time { return time.Now().UTC() },
	}
}

func (s *Sweeper) SetNow(fn func() time.Time) { s.now = fn }

// Tick menjalankan satu putaran sweeper dalam satu transaksi dan mengembalikan jumlah notifikasi
// BARU yang ditulis ke outbox (yang ditolak dedupe tidak dihitung).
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

		// --- Bagian 1: dosis overdue -> MISSED / UNREMINDED per Observer ---
		candidates, err := occRepo.ClaimOverdue(ctx, now, sweepBatch)
		if err != nil {
			return fmt.Errorf("cari overdue: %w", err)
		}
		swept := make([]string, 0, len(candidates))
		for i := range candidates {
			c := &candidates[i]
			// Status dari occurrence_status() memakai jam DB. Kalau menurut DB belum lewat
			// jendela (jam aplikasi dan DB sedikit beda), biarkan untuk tick berikutnya.
			if c.Status != model.StatusMissed && c.Status != model.StatusUnreminded {
				continue
			}
			swept = append(swept, c.ID)

			closedAt := c.DueAt.Add(time.Duration(c.WindowMin) * time.Minute)
			switch {
			case !c.NotifyObserver: // Patient memilih dosis ini tidak dikabarkan (§5.2)
				continue
			case !c.CanReport: // app versi lama: jangan menyimpulkan apa pun (§9.4)
				continue
			case closedAt.Before(now.Add(-alertMaxAge)): // terlalu basi untuk dikabarkan
				continue
			}

			observers, err := observersOf(c.PatientID)
			if err != nil {
				return fmt.Errorf("cari observer occ %s: %w", c.ID, err)
			}
			for _, observerID := range observers {
				if err := enqueue(buildOverdueItem(c, observerID)); err != nil {
					return fmt.Errorf("enqueue overdue occ %s obs %s: %w", c.ID, observerID, err)
				}
			}
		}
		if err := occRepo.MarkSwept(ctx, swept, now); err != nil {
			return fmt.Errorf("tandai swept: %w", err)
		}

		// --- Bagian 2: device diam -> CONTACT_LOST per Observer ---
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
				if err := enqueue(buildContactLostItem(dev, name, observerID, now)); err != nil {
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

// buildOverdueItem membentuk notifikasi untuk Observer tentang satu dosis overdue. Pesan
// membedakan MISSED (alarm tampil, tidak ditandai) dari UNREMINDED (alarm gagal tampil) -- §9.4.
// UNREMINDED eksplisit menyebut HP-nya, bukan orangnya.
func buildOverdueItem(c *model.SweepCandidate, observerID string) *model.NotificationOutbox {
	name := nameOrDefault(c.PatientName)
	var body string
	if c.Status == model.StatusMissed {
		body = capitalize(name) + " belum menandai obat jam " + c.LocalLabel + "."
	} else {
		body = "Pengingat di HP " + name + " gagal muncul jam " + c.LocalLabel + "."
	}
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		// dedupe per (occurrence, observer, jenis) -- §14.10.
		DedupeKey: c.ID + ":" + observerID + ":" + c.Status,
		Payload: model.NotifPayload{
			Title: "Kabar obat " + name,
			Body:  body,
			Data: map[string]string{
				"occurrence_id": c.ID,
				"patient_id":    c.PatientID,
				"type":          c.Status,
			},
		},
	}
}

func buildContactLostItem(dev *model.Device, patientName, observerID string, now time.Time) *model.NotificationOutbox {
	day := now.Format("2006-01-02")
	name := nameOrDefault(patientName)
	return &model.NotificationOutbox{
		ID:           uuid.Must(uuid.NewV7()).String(),
		TargetUserID: observerID,
		DedupeKey:    "contact_lost:" + dev.ID + ":" + observerID + ":" + day,
		Payload: model.NotifPayload{
			Title: "HP " + name + " belum terhubung",
			// Jam terakhir terlihat dikirim lewat data supaya klien memformatnya di zona Observer.
			Body: "HP " + name + " belum mengirim kabar lebih dari 12 jam.",
			Data: map[string]string{
				"device_id":    dev.ID,
				"patient_id":   dev.UserID,
				"last_seen_at": dev.LastSeenAt.UTC().Format(time.RFC3339),
				"type":         model.ContactLost,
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

func capitalize(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

func (s *Sweeper) Start(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := s.Tick(ctx)
			if err != nil {
				slog.Error("sweeper tick gagal", "err", err)
				continue
			}
			if n > 0 {
				slog.Info("sweeper enqueue notifikasi ke observer", "jumlah", n)
			}
		}
	}
}
