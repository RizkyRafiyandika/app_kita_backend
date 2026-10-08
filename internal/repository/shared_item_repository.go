package repository

import (
	"app-kita/internal/model"
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SharedItemRepository interface {
	// Upsert idempoten lewat ON CONFLICT (id) -- klien sudah tahu id-nya (UUIDv7) sebelum kirim,
	// jadi kirim ulang baris yang sama tidak membuat baris baru (§6.3, §14.9).
	Upsert(ctx context.Context, data *model.SharedItem) error
	FindByID(ctx context.Context, id string) (*model.SharedItem, error)
}

type sharedItemRepository struct {
	db *gorm.DB
}

func NewSharedItemRepository(db *gorm.DB) SharedItemRepository {
	return &sharedItemRepository{db: db}
}

func (r *sharedItemRepository) Upsert(ctx context.Context, data *model.SharedItem) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"public_label", "is_active", "updated_at",
		}),
	}).Create(data).Error
}

func (r *sharedItemRepository) FindByID(ctx context.Context, id string) (*model.SharedItem, error) {
	var data model.SharedItem
	if err := r.db.WithContext(ctx).First(&data, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &data, nil
}
