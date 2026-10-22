package repository

import (
	"app-kita/internal/model"
	"context"
	"time"

	"gorm.io/gorm"
)

// MetricsRepository menghitung metrik produk Fase 2 di PRD §17. Semua angka mengukur
// APLIKASINYA (keandalan pengingat, kecepatan kabar ke keluarga), bukan kepatuhan pasien.
type MetricsRepository interface {
	ProductMetrics(ctx context.Context, since, now time.Time) (*model.ProductMetrics, error)
}

type metricsRepository struct {
	db *gorm.DB
}

func NewMetricsRepository(db *gorm.DB) MetricsRepository {
	return &metricsRepository{db: db}
}

func (r *metricsRepository) ProductMetrics(ctx context.Context, since, now time.Time) (*model.ProductMetrics, error) {
	m := &model.ProductMetrics{Since: since}
	db := r.db.WithContext(ctx)

	// % dosis UNREMINDED (target < 5%): dari dosis yang jendelanya sudah tutup dalam periode.
	// reported_status(): dosis yang datanya belum naik sejak jendela tutup adalah NO_REPORT, bukan
	// bukti pengingat gagal, jadi tidak boleh menggelembungkan UNREMINDED.
	if err := db.Raw(`
		SELECT COUNT(*) AS closed,
		       COUNT(*) FILTER (WHERE s.status = 'UNREMINDED') AS unreminded,
		       COUNT(*) FILTER (WHERE s.status = 'NO_REPORT') AS no_report
		FROM occurrences o
		JOIN users u ON u.id = o.patient_id
		CROSS JOIN LATERAL (SELECT reported_status(o.outcome, o.delivery_state, o.due_at, o.window_min, u.last_sync_at) AS status) s
		WHERE o.due_at >= ? AND o.due_at + make_interval(mins => o.window_min) < ?`,
		since, now,
	).Scan(&m.Doses).Error; err != nil {
		return nil, err
	}

	// Alert Observer: porsi UNREMINDED (target turun) dan jeda dari jendela tutup sampai kabar
	// pertama terkirim (target < 15 menit). NO_REPORT juga kabar pertama.
	if err := db.Raw(`
		SELECT COUNT(*) AS total,
		       COUNT(*) FILTER (WHERE ob.payload->'data'->>'type' = 'UNREMINDED') AS unreminded,
		       COUNT(*) FILTER (WHERE ob.payload->'data'->>'type' = 'NO_REPORT') AS no_report,
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM ob.sent_at - (o.due_at + make_interval(mins => o.window_min))))
		           FILTER (WHERE ob.sent_at IS NOT NULL) AS delay_p50_sec,
		       percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM ob.sent_at - (o.due_at + make_interval(mins => o.window_min))))
		           FILTER (WHERE ob.sent_at IS NOT NULL) AS delay_p95_sec
		FROM notification_outbox ob
		JOIN occurrences o ON o.id::text = ob.payload->'data'->>'occurrence_id'
		WHERE ob.payload->'data'->>'type' IN ('MISSED', 'UNREMINDED', 'NO_REPORT')
		  AND ob.created_at >= ? AND ob.created_at < ?`,
		since, now,
	).Scan(&m.ObserverAlerts).Error; err != nil {
		return nil, err
	}

	// % proposal yang dikonfirmasi Patient (terima/tolak) dalam 48 jam (target > 80%). Yang
	// dibatalkan karena revoke tidak dihitung; yang masih pending belum bisa dinilai.
	if err := db.Raw(`
		SELECT COUNT(*) AS total,
		       COUNT(*) FILTER (WHERE status IN ('applied', 'rejected') AND resolved_at - created_at <= interval '48 hours') AS confirmed_within_48h
		FROM edit_proposals
		WHERE created_at >= ? AND created_at < ? AND status IN ('applied', 'rejected', 'expired')`,
		since, now,
	).Scan(&m.Proposals).Error; err != nil {
		return nil, err
	}

	m.Doses.UnremindedPercent = percent(m.Doses.Unreminded, m.Doses.Closed-m.Doses.NoReport)
	m.ObserverAlerts.UnremindedPercent = percent(m.ObserverAlerts.Unreminded, m.ObserverAlerts.Total)
	m.Proposals.ConfirmedPercent = percent(m.Proposals.ConfirmedWithin48h, m.Proposals.Total)
	return m, nil
}

func percent(part, whole int64) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole) * 100
}
