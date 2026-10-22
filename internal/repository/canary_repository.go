package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CanaryRepository interface {
	// Upsert menyimpan satu laporan, idempoten per id (§6.3). Satu-satunya perubahan yang
	// diterima untuk id yang sudah ada: laporan "terlewat" (fired_at NULL) yang belakangan
	// ternyata berbunyi terlambat. Laporan berbunyi tidak pernah ditimpa jadi terlewat.
	Upsert(ctx context.Context, p *model.CanaryPing) error
	// AggregateByManufacturer menghitung per merek untuk kenari yang scheduled_at >= since:
	// total, on_time (|drift| <= onTimeMs), late, missed (tidak berbunyi). Dasar
	// GET /admin/reliability (§17).
	AggregateByManufacturer(ctx context.Context, since time.Time, onTimeMs int64) ([]model.ReliabilityBucket, error)
}

type canaryRepository struct {
	db *gorm.DB
}

func NewCanaryRepository(db *gorm.DB) CanaryRepository {
	return &canaryRepository{db: db}
}

func (r *canaryRepository) Upsert(ctx context.Context, p *model.CanaryPing) error {
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"fired_at", "drift_ms"}),
			Where: clause.Where{Exprs: []clause.Expression{
				clause.Expr{SQL: "canary_pings.fired_at IS NULL AND excluded.fired_at IS NOT NULL AND canary_pings.user_id = excluded.user_id"},
			}},
		}).
		Create(p).Error
}

func (r *canaryRepository) AggregateByManufacturer(ctx context.Context, since time.Time, onTimeMs int64) ([]model.ReliabilityBucket, error) {
	var rows []model.ReliabilityBucket
	// on_time dihitung di SQL: hitung baris yang |drift_ms| <= onTimeMs. percent dihitung di Go
	// supaya pembagian nol (merek tanpa data) tidak jadi masalah.
	err := r.db.WithContext(ctx).
		Model(&model.CanaryPing{}).
		Select(`manufacturer,
			COUNT(*) AS total,
			COUNT(*) FILTER (WHERE fired_at IS NOT NULL AND abs(drift_ms) <= ?) AS on_time,
			COUNT(*) FILTER (WHERE fired_at IS NOT NULL AND abs(drift_ms) > ?) AS late,
			COUNT(*) FILTER (WHERE fired_at IS NULL) AS missed`, onTimeMs, onTimeMs).
		Where("scheduled_at >= ?", since).
		Group("manufacturer").
		Order("total DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].Total > 0 {
			rows[i].OnTimePercent = float64(rows[i].OnTime) / float64(rows[i].Total) * 100
		}
	}
	return rows, nil
}
