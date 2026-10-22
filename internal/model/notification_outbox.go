package model

import "time"

type NotificationOutbox struct {
	ID           string       `gorm:"type:uuid;primaryKey" json:"id"`
	TargetUserID string       `gorm:"type:uuid;not null" json:"target_user_id"`
	Payload      NotifPayload `gorm:"type:jsonb;serializer:json;not null" json:"payload"`
	DedupeKey    string       `gorm:"not null;uniqueIndex" json:"dedupe_key"`
	Attempts     int          `gorm:"not null;default:0" json:"attempts"`
	SendAfter    time.Time    `gorm:"not null;default:now()" json:"send_after"`
	SentAt       *time.Time   `json:"sent_at"`
	LastError    *string      `json:"last_error"`
	CreatedAt    time.Time    `gorm:"not null;default:now()" json:"created_at"`
	AbandonedAt  *time.Time   `json:"abandoned_at"`
	// Belum dipakai: disiapkan untuk eskalasi ke Observer cadangan (§22).
	AcknowledgedAt  *time.Time `json:"acknowledged_at"`
	EscalationLevel *int       `json:"escalation_level"`
}

func (NotificationOutbox) TableName() string { return "notification_outbox" }

// Nilai data.type untuk notifikasi yang ditulis sweeper, selain status dosis (MISSED,
// UNREMINDED) dan ContactLost.
const (
	// NotifNoReport ke Observer: jendela tutup, HP belum mengirim kabar. Bukan tuduhan (§9.4).
	NotifNoReport = StatusNoReport
	// NotifLateReport ke Observer: kabar susulan setelah NO_REPORT, data.status berisi status
	// sebenarnya (TAKEN, SKIPPED, MISSED, atau UNREMINDED).
	NotifLateReport = "LATE_REPORT"
	// NotifSyncRequest ke HP Patient: data message tanpa tampilan, minta app sync sekarang.
	NotifSyncRequest = "sync_request"
)

// NotifPayload: Title dan Body kosong = data message (tidak tampil di HP, hanya membangunkan
// app). TTLSeconds > 0 = notifikasi tidak berguna lagi setelah itu: FCM membuangnya kalau HP
// tidak terjangkau, dan worker berhenti mencoba.
type NotifPayload struct {
	Title      string            `json:"title"`
	Body       string            `json:"body"`
	Data       map[string]string `json:"data,omitempty"`
	TTLSeconds int               `json:"ttl_seconds,omitempty"`
}

// Expired: TTL notifikasi ini sudah lewat dihitung dari saat ditulis.
func (o *NotificationOutbox) Expired(now time.Time) bool {
	ttl := o.Payload.TTLSeconds
	return ttl > 0 && !now.Before(o.CreatedAt.Add(time.Duration(ttl)*time.Second))
}
