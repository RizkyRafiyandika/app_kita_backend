package repository

import (
	"app-kita/internal/model"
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
}

type SyncResult struct {
	Accepted int
	// Rejected berisi id item/occurrence yang tidak ditulis: client_rev basi (§14.9), id milik
	// patient lain, atau id yang sudah dipakai untuk slot jadwal lain.
	Rejected []string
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

		for i := range in.Occurrences {
			occ := &in.Occurrences[i]
			occ.PatientID = in.PatientID // paksa juga
			occ.OriginDevice = in.DeviceID

			// Id yang sudah dipakai patient lain, atau dipakai untuk slot lain, ditolak per baris.
			// Tanpa cek ini, upsert berikutnya menabrak primary key dan membatalkan seluruh batch.
			if ex, ok := existing[occ.ID]; ok && !sameSlot(ex, occ) {
				result.Rejected = append(result.Rejected, occ.ID)
				continue
			}

			accepted, err := occRepo.Upsert(ctx, occ)
			if err != nil {
				return err
			}
			if accepted {
				result.Accepted++
				existing[occ.ID] = *occ
			} else {
				result.Rejected = append(result.Rejected, occ.ID)
			}
		}

		if in.ActiveItemIDs != nil {
			if err := pruneOrphans(tx, in.PatientID, in.Now, *in.ActiveItemIDs); err != nil {
				return err
			}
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

		if err := tx.Model(&model.User{}).Where("id = ?", in.PatientID).
			Updates(map[string]any{
				"horizon_until": in.HorizonUntil,
				"last_sync_at":  in.Now,
			}).Error; err != nil {
			return err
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
//   - shared_items yang ADA di keep tapi nonaktif: diaktifkan lagi. Terjadi saat akun pindah ke HP
//     kosong (obatnya dinonaktifkan) lalu kembali ke HP yang masih menyimpan obatnya.
func pruneOrphans(tx *gorm.DB, patientID string, now time.Time, keep []string) error {
	if len(keep) > 0 {
		if err := tx.Model(&model.SharedItem{}).
			Where("patient_id = ? AND is_active = false AND id IN ?", patientID, keep).
			Updates(map[string]any{"is_active": true, "updated_at": now}).Error; err != nil {
			return err
		}
	}
	items := tx.Model(&model.SharedItem{}).Where("patient_id = ? AND is_active = true", patientID)
	plans := tx.Where(
		"patient_id = ? AND due_at > ? AND outcome = ? AND delivery_state = ? AND swept_at IS NULL",
		patientID, now, model.OutcomeNone, model.DeliveryUnknown,
	)
	// NOT IN dengan daftar kosong bukan SQL sah; daftar kosong = semua obat sudah tidak ada.
	if len(keep) > 0 {
		items = items.Where("id NOT IN ?", keep)
		plans = plans.Where("item_id NOT IN ?", keep)
	}
	if err := items.Updates(map[string]any{"is_active": false, "updated_at": now}).Error; err != nil {
		return err
	}
	return plans.Delete(&model.Occurrence{}).Error
}

// sameSlot: baris lama dan kiriman menunjuk patient, item, dan jadwal yang sama. due_at dibanding
// dengan toleransi di bawah 1 mikrodetik karena Postgres menyimpan timestamptz berpresisi mikrodetik.
func sameSlot(existing model.Occurrence, incoming *model.Occurrence) bool {
	return existing.PatientID == incoming.PatientID &&
		existing.ItemID == incoming.ItemID &&
		existing.DueAt.Sub(incoming.DueAt).Abs() < time.Microsecond
}
