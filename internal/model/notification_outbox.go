package model

import "time"

type NotificationOutbox struct {
	ID             string       `gorm:"type:uuid;primaryKey" json:"id"`
	TargetUserID   string       `gorm:"type:uuid;not null" json:"target_user_id"`
	TargetDeviceID *string      `gorm:"type:uuid" json:"target_device_id"`
	Payload        NotifPayload `gorm:"type:jsonb;serializer:json;not null" json:"payload"`
	DedupeKey      string       `gorm:"not null;uniqueIndex" json:"dedupe_key"`
	Attempts       int          `gorm:"not null;default:0" json:"attempts"`
	SendAfter      time.Time    `gorm:"not null;default:now()" json:"send_after"`
	SentAt         *time.Time   `json:"sent_at"`
	LastError      *string      `json:"last_error"`
	CreatedAt      time.Time    `gorm:"not null;default:now()" json:"created_at"`
	AbandonedAt    *time.Time   `json:"abandoned_at"`
	// Belum dipakai: disiapkan untuk eskalasi ke Observer cadangan (§22).
	AcknowledgedAt  *time.Time `json:"acknowledged_at"`
	EscalationLevel *int       `json:"escalation_level"`
}

func (NotificationOutbox) TableName() string { return "notification_outbox" }

const (
	NotifNoReport              = StatusNoReport
	NotifLateReport            = "LATE_REPORT"
	NotifDoseDue               = "dose_due"
	NotifDoseDismiss           = "dose_dismiss"
	NotifSyncRequest           = "sync_request"
	NotifDeviceTransferRequest  = "device_transfer_request"
	NotifDeviceTransferredEmpty = "device_transferred_empty"
	NotifBackupRecoveryRequest  = "backup_recovery_request"
	NotifBackupRecoveryApproved = "backup_recovery_approved"
	NotifSessionRevoked         = "session_revoked"
)

type NotifPayload struct {
	Title      string            `json:"title"`
	Body       string            `json:"body"`
	Data       map[string]string `json:"data,omitempty"`
	TTLSeconds int               `json:"ttl_seconds,omitempty"`
}

func (o *NotificationOutbox) Expired(now time.Time) bool {
	ttl := o.Payload.TTLSeconds
	return ttl > 0 && !now.Before(o.CreatedAt.Add(time.Duration(ttl)*time.Second))
}
