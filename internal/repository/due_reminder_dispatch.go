package repository

import (
	"app-kita/internal/config"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// DispatchDueReminders mengklaim batch occurrence aktif dalam transaksi [tx], memperbarui
// `observer_remind_count` & `observer_next_remind_at`, dan menulis push `dose_due` per Observer
// sesuai level izinnya. Mengembalikan jumlah baris outbox baru yang berhasil dimasukkan.
func DispatchDueReminders(ctx context.Context, tx *gorm.DB, asOf time.Time, limit int) (int, error) {
	candidates, err := NewOccurrenceRepository(tx).ClaimDueReminders(ctx, asOf, limit)
	if err != nil {
		return 0, fmt.Errorf("cari due reminders: %w", err)
	}
	return dispatchDueCandidates(ctx, tx, candidates, asOf)
}

// DispatchDueRemindersByIDs sama seperti DispatchDueReminders tetapi khusus untuk id tertentu
// (dipakai jalur cepat saat HP Patient baru sync `SHOWN` atau selesai tunda).
func DispatchDueRemindersByIDs(ctx context.Context, tx *gorm.DB, ids []string, asOf time.Time) (int, error) {
	candidates, err := NewOccurrenceRepository(tx).ClaimDueRemindersByIDs(ctx, ids, asOf)
	if err != nil {
		return 0, fmt.Errorf("cari due reminders by ids: %w", err)
	}
	return dispatchDueCandidates(ctx, tx, candidates, asOf)
}

func dispatchDueCandidates(ctx context.Context, tx *gorm.DB, candidates []model.DueReminderCandidate, asOf time.Time) (int, error) {
	if len(candidates) == 0 {
		return 0, nil
	}
	occRepo := NewOccurrenceRepository(tx)
	linkRepo := NewFamilyLinkRepository(tx)
	outbox := NewOutboxRepository(tx)
	obsCache := map[string][]model.ActiveObserver{}
	enqueued := 0

	policy := config.ActiveMonitoringPolicy()

	for i := range candidates {
		c := &candidates[i]
		// Rem otomatis anti-spam: bila HP Patient sudah tidak tersambung >= LongOfflineSuppressAfter
		// (default 24 jam), hentikan pengingat rutin dose_due dan cukup andalkan CONTACT_LOST harian.
		if c.LastSyncAt != nil && asOf.Sub(*c.LastSyncAt) >= policy.LongOfflineSuppressAfter {
			if c.ObserverNextRemindAt != nil {
				if err := occRepo.UpdateObserverNextRemindAt(ctx, c.ID, nil); err != nil {
					return enqueued, fmt.Errorf("bersihkan next remind long-offline occ %s: %w", c.ID, err)
				}
			}
			continue
		}
		maxCount, _, _ := notifier.DueReminderPolicy(c.Priority)
		if c.ObserverRemindCount >= maxCount {
			if c.ObserverNextRemindAt != nil {
				if err := occRepo.UpdateObserverNextRemindAt(ctx, c.ID, nil); err != nil {
					return enqueued, fmt.Errorf("bersihkan next remind occ %s: %w", c.ID, err)
				}
			}
			continue
		}

		observers, ok := obsCache[c.PatientID]
		if !ok {
			var err error
			observers, err = linkRepo.FindActiveObservers(ctx, c.PatientID)
			if err != nil {
				return enqueued, fmt.Errorf("cari observer aktif patient %s: %w", c.PatientID, err)
			}
			obsCache[c.PatientID] = observers
		}
		if len(observers) == 0 {
			continue
		}

		nextCount := c.ObserverRemindCount + 1
		nextAt := notifier.NextDueRemindAt(c.Priority, nextCount, asOf, c.ClosedAt())
		if err := occRepo.UpdateObserverReminder(ctx, c.ID, nextCount, nextAt); err != nil {
			return enqueued, fmt.Errorf("update observer reminder occ %s: %w", c.ID, err)
		}
		offline := notifier.IsPatientOffline(c.LastSyncAt, c.DueAt)
		for _, obs := range observers {
			// Jeda sementara saat HP Patient offline: begitu Observer menekan "Jeda sampai aktif",
			// seluruh pengingat saat offline (awal maupun ulangan) berhenti total dan otomatis aktif
			// lagi saat HP Patient kembali sync.
			if offline && obs.MutedWhileOffline {
				continue
			}
			item := notifier.BuildDoseDueItem(ctx, c, obs, nextCount, asOf)
			inserted, err := outbox.Enqueue(ctx, tx, item)
			if err != nil {
				return enqueued, fmt.Errorf("enqueue dose_due occ %s obs %s: %w", c.ID, obs.ObserverID, err)
			}
			if inserted {
				enqueued++
			}
		}
	}
	return enqueued, nil
}
