package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ControlVisitRepository mengelola penyimpanan jadwal kontrol dokter & daftar antrean di Postgres
// (metadata aman P4). Upsert menjaga kepemilikan patient_id + monotonic client_rev.
type ControlVisitRepository interface {
	Upsert(ctx context.Context, v *model.ControlVisit) (accepted bool, err error)
	ListActiveForObserver(ctx context.Context, patientID string) ([]model.ControlVisit, error)
	FindDueWarTickets(ctx context.Context, now, horizon time.Time) ([]model.ControlSweepCandidate, error)
	FindUpcomingTomorrow(ctx context.Context, from, to time.Time) ([]model.ControlSweepCandidate, error)
	FindExpiringReferrals(ctx context.Context, fromDate, toDate string) ([]model.ControlSweepCandidate, error)
}

type controlVisitRepository struct {
	db *gorm.DB
}

func NewControlVisitRepository(db *gorm.DB) ControlVisitRepository {
	return &controlVisitRepository{db: db}
}

func (r *controlVisitRepository) Upsert(ctx context.Context, v *model.ControlVisit) (bool, error) {
	cols := []string{
		"public_label", "status", "target_date",
		"ticket_open_at", "ticket_open_label",
		"scheduled_at", "scheduled_local_date", "scheduled_local_label",
		"referral_expires_date", "notify_observer", "need_help_booking",
		"client_rev", "deleted_at", "updated_at",
	}
	if v.KeyVersion != nil {
		cols = append(cols, "key_version", "encrypted_payload", "encrypted_notes_payload")
	}
	tx := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns(cols),
		// Tolak ID milik patient lain dan tolak revisi lama (idempoten, client_rev >= lama ditolak jika <).
		Where: clause.Where{Exprs: []clause.Expression{
			gorm.Expr("control_visits.patient_id = EXCLUDED.patient_id"),
			gorm.Expr("control_visits.client_rev < EXCLUDED.client_rev"),
		}},
	}).Create(v)
	if tx.Error != nil {
		return false, tx.Error
	}
	return tx.RowsAffected > 0, nil
}

func (r *controlVisitRepository) ListActiveForObserver(ctx context.Context, patientID string) ([]model.ControlVisit, error) {
	var rows []model.ControlVisit
	err := r.db.WithContext(ctx).
		Where("patient_id = ? AND deleted_at IS NULL AND notify_observer = true AND status IN ?",
			patientID, []string{model.ControlWaitingTicket, model.ControlScheduled, model.ControlInProgress}).
		Order("CASE status WHEN 'IN_PROGRESS' THEN 0 WHEN 'WAITING_TICKET' THEN 1 ELSE 2 END, COALESCE(scheduled_at, ticket_open_at, updated_at) ASC").
		Limit(20).
		Find(&rows).Error
	return rows, err
}

func (r *controlVisitRepository) FindDueWarTickets(ctx context.Context, now, horizon time.Time) ([]model.ControlSweepCandidate, error) {
	var rows []model.ControlSweepCandidate
	err := r.db.WithContext(ctx).Raw(`
		SELECT c.id, c.patient_id, COALESCE(u.display_name, '') AS patient_name,
		       c.public_label, c.status, c.target_date,
		       c.ticket_open_at, c.ticket_open_label,
		       c.scheduled_at, c.scheduled_local_date, c.scheduled_local_label,
		       c.referral_expires_date, c.need_help_booking, u.last_sync_at
		FROM control_visits c
		JOIN users u ON u.id = c.patient_id
		WHERE c.deleted_at IS NULL
		  AND c.notify_observer = true
		  AND c.status = 'WAITING_TICKET'
		  AND c.ticket_open_at IS NOT NULL
		  AND c.ticket_open_at >= ? AND c.ticket_open_at <= ?
		  AND u.deleted_at IS NULL
		LIMIT 200
	`, now, horizon).Scan(&rows).Error
	return rows, err
}

func (r *controlVisitRepository) FindUpcomingTomorrow(ctx context.Context, from, to time.Time) ([]model.ControlSweepCandidate, error) {
	var rows []model.ControlSweepCandidate
	err := r.db.WithContext(ctx).Raw(`
		SELECT c.id, c.patient_id, COALESCE(u.display_name, '') AS patient_name,
		       c.public_label, c.status, c.target_date,
		       c.ticket_open_at, c.ticket_open_label,
		       c.scheduled_at, c.scheduled_local_date, c.scheduled_local_label,
		       c.referral_expires_date, c.need_help_booking, u.last_sync_at
		FROM control_visits c
		JOIN users u ON u.id = c.patient_id
		WHERE c.deleted_at IS NULL
		  AND c.notify_observer = true
		  AND c.status = 'SCHEDULED'
		  AND c.scheduled_at IS NOT NULL
		  AND c.scheduled_at >= ? AND c.scheduled_at <= ?
		  AND u.deleted_at IS NULL
		LIMIT 200
	`, from, to).Scan(&rows).Error
	return rows, err
}

func (r *controlVisitRepository) FindExpiringReferrals(ctx context.Context, fromDate, toDate string) ([]model.ControlSweepCandidate, error) {
	var rows []model.ControlSweepCandidate
	err := r.db.WithContext(ctx).Raw(`
		SELECT c.id, c.patient_id, COALESCE(u.display_name, '') AS patient_name,
		       c.public_label, c.status, c.target_date,
		       c.ticket_open_at, c.ticket_open_label,
		       c.scheduled_at, c.scheduled_local_date, c.scheduled_local_label,
		       c.referral_expires_date, c.need_help_booking, u.last_sync_at
		FROM control_visits c
		JOIN users u ON u.id = c.patient_id
		WHERE c.deleted_at IS NULL
		  AND c.notify_observer = true
		  AND c.status IN ('WAITING_TICKET', 'SCHEDULED')
		  AND c.referral_expires_date IS NOT NULL
		  AND c.referral_expires_date >= ? AND c.referral_expires_date <= ?
		  AND u.deleted_at IS NULL
		LIMIT 200
	`, fromDate, toDate).Scan(&rows).Error
	return rows, err
}
