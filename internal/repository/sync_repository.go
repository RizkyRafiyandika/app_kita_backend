package repository

import (
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SyncRepository membungkus satu transaksi sync (§14.9): upsert shared_items + occurrences,
// update users.horizon_until/last_sync_at, update devices.last_seen_at. Satu baris rusak ->
// transaksi ROLLBACK semuanya, bukan sebagian.
// ErrDeviceInactive: sync dari device yang bukan device aktif akun ini (§12.4).
var ErrDeviceInactive = errors.New("device ini tidak aktif untuk akun ini")

type SyncRepository interface {
	Sync(ctx context.Context, in SyncInput) (SyncResult, error)
}

// SyncInput. PatientID dan DeviceID WAJIB diisi dari identitas terautentikasi (token), BUKAN
// dari body request -- kalau dipercaya dari body, satu user bisa nulis data atas nama
// patient_id siapa pun (IDOR), pola yang sama kayak device_handler.go.
//
// Now dioper dari service (lewat AuthConfig.Now-style field), bukan dipanggil time.Now()
// langsung di sini -- repository cuma nyimpen nilai yang dikasih, service yang mutusin "jam
// berapa sekarang" (biar testable, pola sama kayak AuthService).
type SyncInput struct {
	PatientID     string
	DeviceID      string
	Now           time.Time
	HorizonUntil  time.Time
	Items         []model.SharedItem
	Occurrences   []model.Occurrence
	ControlVisits []model.ControlVisit
	// ActiveItemIDs: nil = jangan bersihkan apa pun (lihat model.SyncRequest).
	ActiveItemIDs *[]string
	// ActiveControlVisitIDs: nil = jangan bersihkan jadwal kontrol; [] = semua jadwal kontrol aktif sudah kosong.
	ActiveControlVisitIDs *[]string
}

// DismissedOccurrence menandakan dosis yang pengingat aktifnya di HP Observer harus segera
// dihentikan (dering/overlay/notifikasi) karena Patient sudah menandai atau menunda.
type DismissedOccurrence struct {
	OccurrenceID string
	Reason       string
}

type SyncResult struct {
	Accepted int
	// Rejected berisi id item/occurrence yang tidak ditulis: client_rev basi (§14.9), id milik
	// patient lain, atau id yang sudah dipakai untuk slot jadwal lain.
	Rejected []string
	// EnqueuedOutbox adalah jumlah baris `dose_due` yang langsung ditulis di dalam transaksi sync.
	EnqueuedOutbox int
	// Dismissed adalah daftar occurrence yang perlu dikirimkan `dose_dismiss` senyap ke Observer.
	Dismissed []DismissedOccurrence
	// OfflineMuteReset bernilai true jika sync ini otomatis mereset minimal satu relasi Observer
	// yang sebelumnya membisukan pengulangan saat HP Patient offline (Gaya A).
	OfflineMuteReset bool
	// Pruned bernilai true jika pruneOrphans atau pruneOrphanControlVisits mengubah/memangkas baris
	// di server (mis. HP baru kosong sync `active_item_ids=[]`), agar layar Observer tetap di-refresh.
	Pruned bool
}

type syncRepository struct {
	db *gorm.DB
}

func NewSyncRepository(db *gorm.DB) SyncRepository {
	return &syncRepository{db: db}
}

func (r *syncRepository) Sync(ctx context.Context, in SyncInput) (SyncResult, error) {
	result := SyncResult{}

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Satu perangkat aktif per Patient (§12.4): HP yang sudah "dipindahkan" tidak boleh lagi
		// menulis riwayat. FOR SHARE menahan ActivateDevice yang berjalan bersamaan.
		var active []string
		if err := tx.Model(&model.Device{}).
			Clauses(clause.Locking{Strength: "SHARE"}).
			Where("id = ? AND user_id = ? AND is_active = true", in.DeviceID, in.PatientID).
			Pluck("id", &active).Error; err != nil {
			return err
		}
		if len(active) == 0 {
			return ErrDeviceInactive
		}

		itemRepo := NewSharedItemRepository(tx)
		occRepo := NewOccurrenceRepository(tx)

		for i := range in.Items {
			in.Items[i].PatientID = in.PatientID // paksa -- jangan percaya body
			in.Items[i].UpdatedAt = in.Now
			accepted, err := itemRepo.Upsert(ctx, &in.Items[i])
			if err != nil {
				return err
			}
			if accepted {
				result.Accepted++
			} else {
				result.Rejected = append(result.Rejected, in.Items[i].ID)
			}
		}

		ids := make([]string, len(in.Occurrences))
		for i := range in.Occurrences {
			ids[i] = in.Occurrences[i].ID
		}
		existing, err := occRepo.FindByIDs(ctx, ids)
		if err != nil {
			return err
		}

		type scheduleAdjust struct {
			occID       string
			itemID      string
			remindCount int
			snoozed     bool
			snoozeUntil *time.Time
			closedAt    time.Time
		}
		var (
			immediateDueIDs []string
			adjustments     []scheduleAdjust
		)

		for i := range in.Occurrences {
			occ := &in.Occurrences[i]
			occ.PatientID = in.PatientID // paksa juga
			occ.OriginDevice = in.DeviceID
			if occ.Outcome != model.OutcomeSnoozed {
				occ.SnoozedUntil = nil
			}

			// Id yang sudah dipakai patient lain, atau dipakai untuk slot lain, ditolak per baris.
			// Tanpa cek ini, upsert berikutnya menabrak primary key dan membatalkan seluruh batch.
			prev, hadPrev := existing[occ.ID]
			if hadPrev && !sameSlot(prev, occ) {
				result.Rejected = append(result.Rejected, occ.ID)
				continue
			}

			accepted, err := occRepo.Upsert(ctx, occ)
			if err != nil {
				return err
			}
			if !accepted {
				result.Rejected = append(result.Rejected, occ.ID)
				continue
			}
			result.Accepted++

			closedAt := occ.DueAt.Add(time.Duration(occ.WindowMin) * time.Minute)
			nextSnapshot := *occ
			nextSnapshot.ObserverRemindCount = prev.ObserverRemindCount
			nextSnapshot.ObserverNextRemindAt = prev.ObserverNextRemindAt

			switch {
			case occ.Outcome == model.OutcomeTaken || occ.Outcome == model.OutcomeSkipped || !occ.NotifyObserver:
				if hadPrev && prev.ObserverNextRemindAt != nil {
					if err := occRepo.UpdateObserverNextRemindAt(ctx, occ.ID, nil); err != nil {
						return err
					}
					nextSnapshot.ObserverNextRemindAt = nil
				}
				if hadPrev && prev.ObserverRemindCount > 0 {
					reason := "taken"
					if occ.Outcome == model.OutcomeSkipped {
						reason = "skipped"
					} else if !occ.NotifyObserver {
						reason = "muted"
					}
					result.Dismissed = append(result.Dismissed, DismissedOccurrence{
						OccurrenceID: occ.ID,
						Reason:       reason,
					})
				}

			case occ.Outcome == model.OutcomeSnoozed:
				adjustments = append(adjustments, scheduleAdjust{
					occID:       occ.ID,
					itemID:      occ.ItemID,
					remindCount: prev.ObserverRemindCount,
					snoozed:     true,
					snoozeUntil: occ.SnoozedUntil,
					closedAt:    closedAt,
				})
				if hadPrev && prev.ObserverRemindCount > 0 &&
					(prev.Outcome != model.OutcomeSnoozed || !sameTimePtr(prev.SnoozedUntil, occ.SnoozedUntil)) {
					result.Dismissed = append(result.Dismissed, DismissedOccurrence{
						OccurrenceID: occ.ID,
						Reason:       "snoozed",
					})
				}

			case occ.Outcome == model.OutcomeNone && occ.NotifyObserver:
				if in.Now.Before(closedAt) && !occ.DueAt.After(in.Now.Add(time.Minute)) {
					switch {
					case prev.ObserverRemindCount == 0 && occ.DeliveryState == model.DeliveryShown:
						immediateDueIDs = append(immediateDueIDs, occ.ID)
					case hadPrev && prev.Outcome == model.OutcomeSnoozed &&
						prev.ObserverNextRemindAt != nil && !in.Now.Add(time.Minute).Before(*prev.ObserverNextRemindAt):
						immediateDueIDs = append(immediateDueIDs, occ.ID)
					case hadPrev && (prev.Outcome == model.OutcomeTaken || prev.Outcome == model.OutcomeSkipped || !prev.NotifyObserver):
						adjustments = append(adjustments, scheduleAdjust{
							occID:       occ.ID,
							itemID:      occ.ItemID,
							remindCount: prev.ObserverRemindCount,
							snoozed:     false,
							closedAt:    closedAt,
						})
					}
				}
			}
			existing[occ.ID] = nextSnapshot
		}

		if len(adjustments) > 0 {
			itemIDs := make([]string, 0, len(adjustments))
			for _, a := range adjustments {
				itemIDs = append(itemIDs, a.itemID)
			}
			prioByItem, err := loadItemPriorities(ctx, tx, in.PatientID, itemIDs)
			if err != nil {
				return err
			}
			for _, a := range adjustments {
				prio := prioByItem[a.itemID]
				var nextAt *time.Time
				if a.snoozed {
					nextAt = notifier.SnoozedRemindAt(prio, a.remindCount, a.snoozeUntil, in.Now, a.closedAt)
				} else {
					nextAt = notifier.NextDueRemindAt(prio, a.remindCount, in.Now, a.closedAt)
				}
				if err := occRepo.UpdateObserverNextRemindAt(ctx, a.occID, nextAt); err != nil {
					return err
				}
			}
		}

		if in.ActiveItemIDs != nil {
			pruned, dismissed, err := pruneOrphans(tx, in.PatientID, in.Now, *in.ActiveItemIDs)
			if err != nil {
				return err
			}
			if pruned {
				result.Pruned = true
			}
			result.Dismissed = append(result.Dismissed, dismissed...)
		}

		if len(in.ControlVisits) > 0 {
			ctrlRepo := NewControlVisitRepository(tx)
			for i := range in.ControlVisits {
				cv := &in.ControlVisits[i]
				cv.PatientID = in.PatientID // paksa identitas token
				cv.UpdatedAt = in.Now
				if cv.CreatedAt.IsZero() {
					cv.CreatedAt = in.Now
				}
				accepted, err := ctrlRepo.Upsert(ctx, cv)
				if err != nil {
					return err
				}
				if accepted {
					result.Accepted++
				} else {
					result.Rejected = append(result.Rejected, cv.ID)
				}
			}
		}

		if in.ActiveControlVisitIDs != nil {
			prunedCtrl, err := pruneOrphanControlVisits(tx, in.PatientID, in.Now, *in.ActiveControlVisitIDs)
			if err != nil {
				return err
			}
			if prunedCtrl {
				result.Pruned = true
			}
		}

		if err := tx.Model(&model.User{}).Where("id = ?", in.PatientID).
			Updates(map[string]any{
				"horizon_until": in.HorizonUntil,
				"last_sync_at":  in.Now,
			}).Error; err != nil {
			return err
		}

		// Gaya A: begitu HP aktif Patient kembali mengirim sync (termasuk heartbeat), otomatis
		// aktifkan lagi pengulangan pengingat bagi Observer yang sempat membisukan saat offline.
		resetRes := tx.Model(&model.FamilyLink{}).
			Where("patient_id = ? AND status = ? AND muted_while_offline = true", in.PatientID, model.LinkActive).
			Update("muted_while_offline", false)
		if resetRes.Error != nil {
			return resetRes.Error
		}
		result.OfflineMuteReset = resetRes.RowsAffected > 0

		// Jalankan SETELAH horizon_until diperbarui agar sync pertama user baru langsung lolos cek horizon.
		if len(immediateDueIDs) > 0 {
			n, err := DispatchDueRemindersByIDs(ctx, tx, immediateDueIDs, in.Now)
			if err != nil {
				return err
			}
			result.EnqueuedOutbox += n
		}

		return tx.Model(&model.Device{}).Where("id = ?", in.DeviceID).
			Update("last_seen_at", in.Now).Error
	})

	return result, err
}

// pruneOrphans: samakan daftar obat aktif di server dengan HP aktif. Dijalankan SETELAH upsert,
// supaya obat yang baru naik di batch yang sama sudah ada saat dibandingkan.
//
//   - shared_items yang tidak ada di keep: dinonaktifkan (bukan dihapus -- riwayat keluarga masih
//     menunjuknya).
//   - occurrence obat itu yang masih rencana murni (belum jatuh tempo, belum pernah tampil, belum
//     ditandai, belum disapu): dihapus. Riwayat yang sudah terjadi tidak disentuh.
//   - occurrence obat itu yang sedang jatuh tempo hari ini (due_at <= now, belum ditandai & belum
//     disapu) ATAU belum pernah dilaporkan berbunyi oleh perangkat mana pun (delivery_state=UNKNOWN
//     & belum ditandai — termasuk yang sudah disapu sebagai NO_REPORT saat HP lama offline):
//     notify_observer dimatikan + swept_at diisi bila masih kosong + observer_next_remind_at
//     dikosongkan, serta mengembalikan `dose_dismiss` khusus untuk yang masih aktif/belum disapu.
//     Riwayat nyata (TAKEN, SKIPPED, atau MISSED yang pernah berbunyi delivery_state=SHOWN) tetap utuh.
//   - shared_items yang ADA di keep tapi nonaktif: diaktifkan lagi. Terjadi saat akun pindah ke HP
//     kosong (obatnya dinonaktifkan) lalu kembali ke HP yang masih menyimpan obatnya.
func pruneOrphans(tx *gorm.DB, patientID string, now time.Time, keep []string) (bool, []DismissedOccurrence, error) {
	pruned := false
	if len(keep) > 0 {
		res := tx.Model(&model.SharedItem{}).
			Where("patient_id = ? AND is_active = false AND id IN ?", patientID, keep).
			Updates(map[string]any{"is_active": true, "updated_at": now})
		if res.Error != nil {
			return false, nil, res.Error
		}
		if res.RowsAffected > 0 {
			pruned = true
		}
	}

	items := tx.Model(&model.SharedItem{}).Where("patient_id = ? AND is_active = true", patientID)
	plans := tx.Where(
		"patient_id = ? AND due_at > ? AND outcome = ? AND delivery_state = ? AND swept_at IS NULL",
		patientID, now, model.OutcomeNone, model.DeliveryUnknown,
	)
	activeDue := tx.Model(&model.Occurrence{}).Where(
		"patient_id = ? AND due_at <= ? AND outcome IN ? AND notify_observer = true AND (swept_at IS NULL OR delivery_state = ?)",
		patientID, now, []string{model.OutcomeNone, model.OutcomeSnoozed}, model.DeliveryUnknown,
	)
	// NOT IN dengan daftar kosong bukan SQL sah; daftar kosong = semua obat sudah tidak ada.
	if len(keep) > 0 {
		items = items.Where("id NOT IN ?", keep)
		plans = plans.Where("item_id NOT IN ?", keep)
		activeDue = activeDue.Where("item_id NOT IN ?", keep)
	}

	// Cari dosis aktif yang sempat membunyikan pengingat di HP Observer agar bisa dikirim `dose_dismiss`.
	var activeRows []struct {
		ID                  string     `gorm:"column:id"`
		ObserverRemindCount int        `gorm:"column:observer_remind_count"`
		SweptAt             *time.Time `gorm:"column:swept_at"`
	}
	if err := activeDue.Select("id, observer_remind_count, swept_at").Scan(&activeRows).Error; err != nil {
		return false, nil, err
	}
	var dismissed []DismissedOccurrence
	if len(activeRows) > 0 {
		ids := make([]string, len(activeRows))
		for i, row := range activeRows {
			ids[i] = row.ID
			if row.SweptAt == nil && row.ObserverRemindCount > 0 {
				dismissed = append(dismissed, DismissedOccurrence{
					OccurrenceID: row.ID,
					Reason:       "removed",
				})
			}
		}
		res := tx.Model(&model.Occurrence{}).
			Where("id IN ?", ids).
			Updates(map[string]any{
				"notify_observer":         false,
				"swept_at":                gorm.Expr("COALESCE(swept_at, ?)", now),
				"observer_next_remind_at": nil,
			})
		if res.Error != nil {
			return false, nil, res.Error
		}
		if res.RowsAffected > 0 {
			pruned = true
		}
	}

	itemRes := items.Updates(map[string]any{"is_active": false, "updated_at": now})
	if itemRes.Error != nil {
		return false, nil, itemRes.Error
	}
	if itemRes.RowsAffected > 0 {
		pruned = true
	}
	planRes := plans.Delete(&model.Occurrence{})
	if planRes.Error != nil {
		return false, nil, planRes.Error
	}
	if planRes.RowsAffected > 0 {
		pruned = true
	}
	return pruned, dismissed, nil
}

// pruneOrphanControlVisits menonaktifkan jadwal kontrol aktif lama di server yang sudah tidak ada
// di HP aktif (mis. pindah ke HP baru tanpa paket atau Mode Privat Penuh). Disimpan secara
// soft-delete (`deleted_at = now`, `notify_observer = false`) agar aman bila HP lama nanti
// melakukan resync ulang dengan `client_rev` lebih tinggi.
func pruneOrphanControlVisits(tx *gorm.DB, patientID string, now time.Time, keep []string) (bool, error) {
	q := tx.Model(&model.ControlVisit{}).
		Where("patient_id = ? AND deleted_at IS NULL AND status IN ?",
			patientID, []string{model.ControlWaitingTicket, model.ControlScheduled, model.ControlInProgress})
	if len(keep) > 0 {
		q = q.Where("id NOT IN ?", keep)
	}
	res := q.Updates(map[string]any{
		"deleted_at":        now,
		"notify_observer":   false,
		"need_help_booking": false,
		"updated_at":        now,
	})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// PruneAllActivePlans membersihkan seluruh rencana obat & jadwal kontrol aktif milik patient
// tanpa menghapus riwayat kepatuhan masa lalu. Dipakai saat pindah HP selesai tanpa paket data.
func PruneAllActivePlans(tx *gorm.DB, patientID string, now time.Time) (bool, []DismissedOccurrence, error) {
	prunedItems, dismissed, err := pruneOrphans(tx, patientID, now, nil)
	if err != nil {
		return false, nil, err
	}
	prunedControls, err := pruneOrphanControlVisits(tx, patientID, now, nil)
	if err != nil {
		return false, nil, err
	}
	return prunedItems || prunedControls, dismissed, nil
}

// sameSlot: baris lama dan kiriman menunjuk patient, item, dan jadwal yang sama. due_at dibanding
// dengan toleransi di bawah 1 mikrodetik karena Postgres menyimpan timestamptz berpresisi mikrodetik.
func sameSlot(existing model.Occurrence, incoming *model.Occurrence) bool {
	return existing.PatientID == incoming.PatientID &&
		existing.ItemID == incoming.ItemID &&
		existing.DueAt.Sub(incoming.DueAt).Abs() < time.Microsecond
}

func sameTimePtr(a, b *time.Time) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Sub(*b).Abs() < time.Second
}

func loadItemPriorities(ctx context.Context, tx *gorm.DB, patientID string, itemIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(itemIDs))
	var rows []struct {
		ID       string `gorm:"column:id"`
		Priority string `gorm:"column:priority"`
	}
	if err := tx.WithContext(ctx).
		Table("shared_items").
		Select("id, COALESCE(priority, 'NORMAL') AS priority").
		Where("patient_id = ? AND id IN ?", patientID, itemIDs).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = r.Priority
	}
	return out, nil
}
