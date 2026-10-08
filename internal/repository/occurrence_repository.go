package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type OccurrenceRepository interface {
	Upsert(ctx context.Context, data *model.Occurrence) (accepted bool, err error)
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
		Columns: []clause.Column{{Name: "id"}},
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
