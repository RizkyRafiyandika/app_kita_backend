package repository

import (
	"app-kita/internal/model"
	"context"
	"errors"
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
	// ClaimOverdue mengunci (FOR UPDATE SKIP LOCKED) sampai limit occurrence yang jendelanya
	// sudah lewat per asOf, belum ditandai, belum ditimbang sweeper, belum dikabarkan NO_REPORT,
	// dan masih di dalam horizon Patient (§9.4). Status dari reported_status(). Wajib dipanggil
	// di dalam transaksi.
	ClaimOverdue(ctx context.Context, asOf time.Time, limit int) ([]model.SweepCandidate, error)
	// ClaimAwaitingReport: occurrence yang sudah dikabarkan NO_REPORT dan menunggu data susulan,
	// apa pun outcome-nya sekarang. Wajib dipanggil di dalam transaksi.
	ClaimAwaitingReport(ctx context.Context, limit int) ([]model.SweepCandidate, error)
	// MarkSwept menandai occurrence sudah ditimbang sweeper, supaya tidak dibaca ulang tiap tick.
	MarkSwept(ctx context.Context, ids []string, now time.Time) error
	// MarkSyncRequested: HP Patient sudah diminta sync untuk occurrence ini.
	MarkSyncRequested(ctx context.Context, ids []string, now time.Time) error
	// MarkNoReport: keluarga sudah dikabari "belum ada kabar" untuk occurrence ini.
	MarkNoReport(ctx context.Context, ids []string, now time.Time) error
	// ClaimDueReminders mengunci (FOR UPDATE SKIP LOCKED) occurrence aktif yang siap dikabarkan ke
	// Observer (awal maupun pengulangan IMPORTANT/URGENT) selama jendela dosis masih buka.
	ClaimDueReminders(ctx context.Context, asOf time.Time, limit int) ([]model.DueReminderCandidate, error)
	// ClaimDueRemindersByIDs sama seperti ClaimDueReminders tetapi dibatasi pada id tertentu untuk
	// pengiriman instan saat HP Patient baru saja sync (mengizinkan toleransi skew jam 1 menit).
	ClaimDueRemindersByIDs(ctx context.Context, ids []string, asOf time.Time) ([]model.DueReminderCandidate, error)
	// UpdateObserverReminder memperbarui jumlah pengiriman dan jadwal pengingat berikutnya.
	UpdateObserverReminder(ctx context.Context, id string, count int, nextAt *time.Time) error
	// UpdateObserverNextRemindAt hanya menggeser / mengosongkan jadwal pengingat berikutnya.
	UpdateObserverNextRemindAt(ctx context.Context, id string, nextAt *time.Time) error
	// FindForObserver: occurrence patient dengan local_date dalam [from, to] (YYYY-MM-DD), status
	// dari reported_status() (NO_REPORT kalau HP belum sync sejak jendela tutup), urut due_at.
	// Baris notify_observer=false tidak ikut (§5.2).
	FindForObserver(ctx context.Context, patientID, from, to string) ([]model.ObservedOccurrence, error)
	// FindAnchor: occurrence terakhir yang due_at <= asOf, atau kalau tidak ada, yang pertama
	// sesudahnya. Dipakai untuk menurunkan selisih jam lokal Patient (lihat ObservedService).
	FindAnchor(ctx context.Context, patientID string, asOf time.Time) (*model.Occurrence, error)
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
			"fired_at", "outcome", "acted_at", "snoozed_until", "notify_observer",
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
		Select("id", "patient_id", "item_id", "due_at", "outcome", "delivery_state",
			"notify_observer", "snoozed_until", "observer_remind_count", "observer_next_remind_at").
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

const sweepColumns = `
	o.id, o.patient_id, COALESCE(u.display_name, '') AS patient_name, o.local_label,
	COALESCE(s.public_label, '') AS item_label, COALESCE(s.priority, 'NORMAL') AS priority,
	o.due_at, o.window_min, o.notify_observer, o.acted_at, o.sync_requested_at, u.last_sync_at,
	reported_status(o.outcome, o.delivery_state, o.due_at, o.window_min, u.last_sync_at) AS status,
	COALESCE(? = ANY(d.capabilities), false) AS can_report`

const sweepItemJoin = `LEFT JOIN shared_items s ON s.id = o.item_id AND s.patient_id = o.patient_id`

func (r *occurrenceRepository) ClaimOverdue(ctx context.Context, asOf time.Time, limit int) ([]model.SweepCandidate, error) {
	var rows []model.SweepCandidate
	err := r.db.WithContext(ctx).Raw(`
		SELECT `+sweepColumns+`
		FROM occurrences o
		JOIN users u ON u.id = o.patient_id
		LEFT JOIN devices d ON d.id = o.origin_device
		`+sweepItemJoin+`
		WHERE o.outcome IN ('NONE', 'SNOOZED') AND o.swept_at IS NULL
		  AND o.no_report_at IS NULL
		  AND COALESCE(s.is_active, true) = true
		  AND o.due_at < ?
		  AND o.due_at + make_interval(mins => o.window_min) < ?
		  AND o.due_at < u.horizon_until
		ORDER BY o.due_at
		LIMIT ?
		FOR UPDATE OF o SKIP LOCKED`,
		model.CapabilityDeliveryState, asOf, asOf, limit,
	).Scan(&rows).Error
	return rows, err
}

func (r *occurrenceRepository) ClaimAwaitingReport(ctx context.Context, limit int) ([]model.SweepCandidate, error) {
	var rows []model.SweepCandidate
	// Predikat sama dengan idx_occ_awaiting_report.
	err := r.db.WithContext(ctx).Raw(`
		SELECT `+sweepColumns+`
		FROM occurrences o
		JOIN users u ON u.id = o.patient_id
		LEFT JOIN devices d ON d.id = o.origin_device
		`+sweepItemJoin+`
		WHERE o.no_report_at IS NOT NULL AND o.swept_at IS NULL
		ORDER BY o.due_at
		LIMIT ?
		FOR UPDATE OF o SKIP LOCKED`,
		model.CapabilityDeliveryState, limit,
	).Scan(&rows).Error
	return rows, err
}

func (r *occurrenceRepository) MarkSwept(ctx context.Context, ids []string, now time.Time) error {
	return r.stamp(ctx, "swept_at", ids, now)
}

func (r *occurrenceRepository) MarkSyncRequested(ctx context.Context, ids []string, now time.Time) error {
	return r.stamp(ctx, "sync_requested_at", ids, now)
}

func (r *occurrenceRepository) MarkNoReport(ctx context.Context, ids []string, now time.Time) error {
	return r.stamp(ctx, "no_report_at", ids, now)
}

// stamp mengisi satu kolom waktu milik sweeper. column selalu konstanta dari pemanggil di file ini.
func (r *occurrenceRepository) stamp(ctx context.Context, column string, ids []string, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&model.Occurrence{}).
		Where("id IN ?", ids).
		Update(column, now).Error
}

const dueReminderSelect = `
	SELECT o.id, o.patient_id, COALESCE(u.display_name, '') AS patient_name,
	       o.item_id, COALESCE(s.public_label, '') AS item_label,
	       COALESCE(s.priority, 'NORMAL') AS priority,
	       s.key_version, s.encrypted_payload,
	       o.local_label, o.due_at, o.window_min, o.snoozed_until, u.last_sync_at,
	       o.observer_remind_count, o.observer_next_remind_at,
	       (SELECT COUNT(*) FROM occurrences o2
	         WHERE o2.patient_id = o.patient_id AND o2.local_date = o.local_date
	           AND o2.notify_observer = true
	           AND (o2.due_at < o.due_at OR (o2.due_at = o.due_at AND o2.id <= o.id))) AS slot_index,
	       (SELECT COUNT(*) FROM occurrences o2
	         WHERE o2.patient_id = o.patient_id AND o2.local_date = o.local_date
	           AND o2.notify_observer = true) AS slot_total
	FROM occurrences o
	JOIN users u ON u.id = o.patient_id
	LEFT JOIN shared_items s ON s.id = o.item_id AND s.patient_id = o.patient_id`

const dueReminderReadyPredicate = `
	  AND o.outcome IN ('NONE', 'SNOOZED')
	  AND o.notify_observer = true
	  AND o.swept_at IS NULL
	  AND COALESCE(s.is_active, true) = true
	  AND o.due_at + make_interval(mins => o.window_min) > ?
	  AND o.due_at < u.horizon_until
	  AND (o.snoozed_until IS NULL OR o.snoozed_until <= ?)
	  AND (
	      (o.observer_remind_count = 0 AND o.observer_next_remind_at IS NULL)
	      OR (o.observer_next_remind_at IS NOT NULL AND o.observer_next_remind_at <= ?)
	  )
	  AND EXISTS (
	      SELECT 1 FROM family_links fl
	      WHERE fl.patient_id = o.patient_id AND fl.status = 'active' AND fl.observer_id IS NOT NULL
	  )`

func (r *occurrenceRepository) ClaimDueReminders(ctx context.Context, asOf time.Time, limit int) ([]model.DueReminderCandidate, error) {
	var rows []model.DueReminderCandidate
	err := r.db.WithContext(ctx).Raw(
		dueReminderSelect+`
		WHERE o.due_at <= ?`+dueReminderReadyPredicate+`
		ORDER BY COALESCE(o.observer_next_remind_at, o.due_at)
		LIMIT ?
		FOR UPDATE OF o SKIP LOCKED`,
		asOf, asOf, asOf, asOf, limit,
	).Scan(&rows).Error
	return rows, err
}

func (r *occurrenceRepository) ClaimDueRemindersByIDs(ctx context.Context, ids []string, asOf time.Time) ([]model.DueReminderCandidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []model.DueReminderCandidate
	// Toleransi skew jam 1 menit bila alarm HP Patient berbunyi sedikit lebih awal dari jam server.
	dueCeiling := asOf.Add(time.Minute)
	err := r.db.WithContext(ctx).Raw(
		dueReminderSelect+`
		WHERE o.id IN ?
		  AND o.due_at <= ?`+dueReminderReadyPredicate+`
		ORDER BY o.due_at
		FOR UPDATE OF o SKIP LOCKED`,
		ids, dueCeiling, asOf, dueCeiling, dueCeiling,
	).Scan(&rows).Error
	return rows, err
}

func (r *occurrenceRepository) UpdateObserverReminder(ctx context.Context, id string, count int, nextAt *time.Time) error {
	return r.db.WithContext(ctx).Model(&model.Occurrence{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"observer_remind_count":   count,
			"observer_next_remind_at": nextAt,
		}).Error
}

func (r *occurrenceRepository) UpdateObserverNextRemindAt(ctx context.Context, id string, nextAt *time.Time) error {
	return r.db.WithContext(ctx).Model(&model.Occurrence{}).
		Where("id = ?", id).
		Update("observer_next_remind_at", nextAt).Error
}

func (r *occurrenceRepository) FindForObserver(ctx context.Context, patientID, from, to string) ([]model.ObservedOccurrence, error) {
	var rows []model.ObservedOccurrence
	err := r.db.WithContext(ctx).
		Table("occurrences AS o").
		Select(`o.id, o.item_id, o.due_at, o.local_label, o.local_date,
			reported_status(o.outcome, o.delivery_state, o.due_at, o.window_min, u.last_sync_at) AS status,
			s.public_label,
			COALESCE(s.priority, 'NORMAL') AS priority,
			CASE WHEN o.outcome = 'SNOOZED' THEN o.snoozed_until ELSE NULL END AS snoozed_until,
			COALESCE(s.is_active, true) AS item_active`).
		Joins("JOIN users u ON u.id = o.patient_id").
		Joins("LEFT JOIN shared_items s ON s.id = o.item_id AND s.patient_id = o.patient_id").
		Where("o.patient_id = ? AND o.local_date BETWEEN ? AND ? AND o.notify_observer", patientID, from, to).
		Order("o.due_at").
		Scan(&rows).Error
	return rows, err
}

func (r *occurrenceRepository) FindAnchor(ctx context.Context, patientID string, asOf time.Time) (*model.Occurrence, error) {
	var occ model.Occurrence
	err := r.db.WithContext(ctx).
		Where("patient_id = ? AND due_at <= ?", patientID, asOf).
		Order("due_at DESC").
		First(&occ).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = r.db.WithContext(ctx).
			Where("patient_id = ? AND due_at > ?", patientID, asOf).
			Order("due_at").
			First(&occ).Error
	}
	if err != nil {
		return nil, err
	}
	return &occ, nil
}
