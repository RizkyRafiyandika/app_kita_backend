package model

import "time"

// CanaryPing adalah satu laporan alarm kenari dari klien (§8.6): berbunyi (fired_at terisi) atau
// tidak berbunyi sama sekali (fired_at NULL). Yang kedua justru data paling penting untuk R1.
type CanaryPing struct {
	ID             string     `gorm:"type:uuid;primaryKey" json:"id"`
	UserID         string     `gorm:"type:uuid;not null" json:"user_id"`
	ScheduledAt    time.Time  `gorm:"not null" json:"scheduled_at"`
	FiredAt        *time.Time `json:"fired_at"`
	DriftMs        *int64     `json:"drift_ms"`
	Manufacturer   string     `gorm:"not null;default:unknown" json:"manufacturer"`
	AndroidVersion string     `gorm:"not null;default:unknown" json:"android_version"`
	AppVersion     string     `gorm:"not null;default:unknown" json:"app_version"`
	CreatedAt      time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (CanaryPing) TableName() string { return "canary_pings" }

// CanaryPingRequest: payload ingest dari klien. user_id diambil dari token, bukan body.
// fired_at null = kenari terlewat (tidak pernah berbunyi).
type CanaryPingRequest struct {
	ID             string     `json:"id"`
	ScheduledAt    time.Time  `json:"scheduled_at"`
	FiredAt        *time.Time `json:"fired_at"`
	Manufacturer   string     `json:"manufacturer"`
	AndroidVersion string     `json:"android_version"`
	AppVersion     string     `json:"app_version"`
}

// ReliabilityBucket adalah agregat keandalan kenari untuk satu merek HP (§17). Penyebut
// on_time_percent adalah SEMUA kenari terjadwal, termasuk yang tidak berbunyi.
type ReliabilityBucket struct {
	Manufacturer  string  `json:"manufacturer"`
	Total         int64   `json:"total"`
	OnTime        int64   `json:"on_time"` // berbunyi dengan drift dalam ambang (default ±2 menit)
	Late          int64   `json:"late"`    // berbunyi, tapi di luar ambang
	Missed        int64   `json:"missed"`  // tidak berbunyi sama sekali
	OnTimePercent float64 `json:"on_time_percent"`
}

// ProductMetrics: metrik Fase 2 di PRD §17, untuk GET /admin/metrics.
type ProductMetrics struct {
	Since          time.Time            `json:"since"`
	Doses          DoseMetrics          `json:"doses"`
	ObserverAlerts ObserverAlertMetrics `json:"observer_alerts"`
	Proposals      ProposalMetrics      `json:"proposals"`
}

type DoseMetrics struct {
	Closed     int64 `json:"closed"`     // dosis yang jendelanya sudah tutup
	Unreminded int64 `json:"unreminded"` // di antaranya, pengingat gagal tampil
	NoReport   int64 `json:"no_report"`  // di antaranya, HP belum mengirim kabar sejak jendela tutup
	// UnremindedPercent dihitung dari dosis yang statusnya sudah diketahui (closed - no_report).
	UnremindedPercent float64 `json:"unreminded_percent" gorm:"-"`
}

// ObserverAlertMetrics: kabar PERTAMA ke keluarga tentang dosis (MISSED, UNREMINDED, NO_REPORT).
// Kabar susulan (LATE_REPORT) tidak dihitung.
type ObserverAlertMetrics struct {
	Total             int64    `json:"total"`
	Unreminded        int64    `json:"unreminded"`
	UnremindedPercent float64  `json:"unreminded_percent" gorm:"-"`
	NoReport          int64    `json:"no_report"`
	DelayP50Sec       *float64 `json:"delay_p50_sec"` // jendela tutup -> FCM terkirim
	DelayP95Sec       *float64 `json:"delay_p95_sec"`
}

type ProposalMetrics struct {
	Total              int64   `json:"total"`
	ConfirmedWithin48h int64   `json:"confirmed_within_48h" gorm:"column:confirmed_within_48h"`
	ConfirmedPercent   float64 `json:"confirmed_percent" gorm:"-"`
}
