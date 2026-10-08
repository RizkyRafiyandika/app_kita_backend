package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
)

// SyncRepository membungkus satu transaksi sync (§14.9): upsert shared_items + occurrences,
// update users.horizon_until/last_sync_at, update devices.last_seen_at. Satu baris rusak ->
// transaksi ROLLBACK semuanya, bukan sebagian.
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
	PatientID    string
	DeviceID     string
	Now          time.Time
	HorizonUntil time.Time
	Items        []model.SharedItem
	Occurrences  []model.Occurrence
}

type SyncResult struct {
	Accepted int
	Rejected []string // ID occurrence yang ditolak karena client_rev basi (§14.9)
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
		itemRepo := NewSharedItemRepository(tx)
		occRepo := NewOccurrenceRepository(tx)

		for i := range in.Items {
			in.Items[i].PatientID = in.PatientID // paksa -- jangan percaya body
			in.Items[i].UpdatedAt = in.Now
			if err := itemRepo.Upsert(ctx, &in.Items[i]); err != nil {
				return err
			}
			result.Accepted++
		}

		for i := range in.Occurrences {
			in.Occurrences[i].PatientID = in.PatientID // paksa juga
			in.Occurrences[i].OriginDevice = in.DeviceID
			accepted, err := occRepo.Upsert(ctx, &in.Occurrences[i])
			if err != nil {
				return err
			}
			if accepted {
				result.Accepted++
			} else {
				result.Rejected = append(result.Rejected, in.Occurrences[i].ID)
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
