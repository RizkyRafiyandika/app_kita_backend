package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type OccurrenceRepository interface {
	// Upsert idempoten per slot jadwal (patient_id, item_id, due_at) -- kunci yang sama dengan
	// PRD §14.9. Baris hanya ditimpa kalau client_rev kiriman lebih besar; accepted=false berarti
	// server sudah punya revisi yang sama atau lebih baru. Pemanggil wajib memastikan id-nya tidak
	// dipakai patient lain atau slot lain lebih dulu (lihat FindByIDs).
	Upsert(ctx context.Context, data *model.Occurrence) (accepted bool, err error)
	// FindByIDs mengembalikan baris yang sudah ada untuk id-id ini, dipetakan per id.
	FindByIDs(ctx context.Context, ids []string) (map[string]model.Occurrence, error)
	FindByID(ctx context.Context, id string) (*model.Occurrence, error)
	FindOverdueUnacted(ctx context.Context, asOf time.Time) ([]model.Occurrence, error)
}

type occurrenceRepository struct {
	db *gorm.DB
}

func NewOccurrenceRepository(db *gorm.DB) OccurrenceRepository {
	return &occurrenceRepository{db: db}
}

func (r *occurrenceRepository) Upsert(ctx context.Context, data *model.Occurrence) (bool, error) {
	tx := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		// patient_id ada di kunci konflik, jadi upsert tidak pernah bisa menyentuh baris milik
		// patient lain. Kolom id sengaja tidak di-update: slot yang sama dengan id baru (mis.
		// setelah reinstall) tetap memakai id lama.
		Columns: []clause.Column{{Name: "patient_id"}, {Name: "item_id"}, {Name: "due_at"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"window_min", "local_label", "local_date", "delivery_state",
			"fired_at", "outcome", "acted_at", "notify_observer",
			"origin_device", "client_rev",
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "excluded.client_rev > occurrences.client_rev"},
			},
		},
	}).Create(data)

	return tx.RowsAffected > 0, tx.Error
}

func (r *occurrenceRepository) FindByIDs(ctx context.Context, ids []string) (map[string]model.Occurrence, error) {
	out := make(map[string]model.Occurrence, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []model.Occurrence
	if err := r.db.WithContext(ctx).
		Select("id", "patient_id", "item_id", "due_at").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

func (r *occurrenceRepository) FindByID(ctx context.Context, id string) (*model.Occurrence, error) {
	var data model.Occurrence
	if err := r.db.WithContext(ctx).First(&data, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &data, nil
}

func (r *occurrenceRepository) FindOverdueUnacted(ctx context.Context, asOf time.Time) ([]model.Occurrence, error) {
	var rows []model.Occurrence
	err := r.db.WithContext(ctx).
		Model(&model.Occurrence{}).
		Joins("JOIN users ON users.id = occurrences.patient_id").
		Where("occurrences.outcome = ?", model.OutcomeNone).
		Where("occurrences.due_at + (occurrences.window_min || ' minutes')::interval < ?", asOf).
		Where("occurrences.due_at < users.horizon_until").
		Find(&rows).Error
	return rows, err
}
