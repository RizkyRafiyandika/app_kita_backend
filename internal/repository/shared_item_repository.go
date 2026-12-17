package repository

import (
	"app-kita/internal/model"
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SharedItemRepository interface {
	// Upsert idempoten lewat ON CONFLICT (id) -- klien sudah tahu id-nya (UUIDv7) sebelum kirim,
	// jadi kirim ulang baris yang sama tidak membuat baris baru (§6.3, §14.9). accepted=false
	// berarti id itu milik patient lain dan barisnya tidak disentuh.
	Upsert(ctx context.Context, data *model.SharedItem) (accepted bool, err error)
	FindByID(ctx context.Context, id string) (*model.SharedItem, error)
}

type sharedItemRepository struct {
	db *gorm.DB
}

func NewSharedItemRepository(db *gorm.DB) SharedItemRepository {
	return &sharedItemRepository{db: db}
}

func (r *sharedItemRepository) Upsert(ctx context.Context, data *model.SharedItem) (bool, error) {
	columns := []string{"public_label", "is_active", "updated_at"}
	// priority hanya ditimpa kalau dikirim: app versi lama yang belum kenal field ini tidak boleh
	// mereset obat URGENT menjadi NORMAL.
	if data.Priority != nil {
		columns = append(columns, "priority")
	}
	// Ciphertext E2EE hanya ditimpa bila klien mengirim key_version (klien lama tidak menghapusnya).
	if data.KeyVersion != nil {
		columns = append(columns, "key_version", "encrypted_payload")
	}
	tx := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns(columns),
		// Tanpa syarat ini, siapa pun yang tahu id item bisa menimpa label milik patient lain.
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "shared_items.patient_id = excluded.patient_id"},
		}},
	}).Create(data)
	return tx.RowsAffected > 0, tx.Error
}

func (r *sharedItemRepository) FindByID(ctx context.Context, id string) (*model.SharedItem, error) {
	var data model.SharedItem
	if err := r.db.WithContext(ctx).First(&data, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &data, nil
}
