package model

import "time"

const (
	ControlWaitingTicket = "WAITING_TICKET"
	ControlScheduled     = "SCHEDULED"
	ControlInProgress    = "IN_PROGRESS"
	ControlCompleted     = "COMPLETED"
	ControlCancelled     = "CANCELLED"
)

// ControlVisit menyimpan metadata jadwal kontrol dokter & daftar antrean (BPJS/RS) yang aman
// privasi (P4). Detail sensitif (nama dokter, nama RS, nomor antrean, catatan persiapan, audio,
// ringkasan konsultasi) tetap 100% lokal di Room HP Patient.
type ControlVisit struct {
	ID                  string     `gorm:"type:uuid;primaryKey" json:"id"`
	PatientID           string     `gorm:"type:uuid;not null" json:"-"`
	PublicLabel         *string    `gorm:"type:varchar(80)" json:"public_label,omitempty"`
	Status              string     `gorm:"type:varchar(24);not null" json:"status"`
	TargetDate          *string    `gorm:"type:varchar(10)" json:"target_date,omitempty"`
	TicketOpenAt        *time.Time `json:"ticket_open_at,omitempty"`
	TicketOpenLabel     *string    `gorm:"type:varchar(5)" json:"ticket_open_label,omitempty"`
	ScheduledAt         *time.Time `json:"scheduled_at,omitempty"`
	ScheduledLocalDate  *string    `gorm:"type:varchar(10)" json:"scheduled_local_date,omitempty"`
	ScheduledLocalLabel *string    `gorm:"type:varchar(5)" json:"scheduled_local_label,omitempty"`
	ReferralExpiresDate *string    `gorm:"type:varchar(10)" json:"referral_expires_date,omitempty"`
	NotifyObserver      bool       `gorm:"not null;default:true" json:"notify_observer"`
	NeedHelpBooking     bool       `gorm:"not null;default:false" json:"need_help_booking"`
	ClientRev             int64      `gorm:"not null;default:1" json:"client_rev"`
	KeyVersion            *int       `json:"key_version,omitempty"`
	EncryptedPayload      []byte     `json:"encrypted_payload,omitempty"`
	EncryptedNotesPayload []byte     `json:"encrypted_notes_payload,omitempty"`
	DeletedAt             *time.Time `json:"deleted_at,omitempty"`
	UpdatedAt           time.Time  `gorm:"not null;default:now()" json:"-"`
	CreatedAt           time.Time  `gorm:"not null;default:now()" json:"-"`
}

func (ControlVisit) TableName() string { return "control_visits" }

// ControlSweepCandidate adalah proyeksi jadwal kontrol aktif untuk Sweeper notifikasi keluarga.
type ControlSweepCandidate struct {
	ID                  string
	PatientID           string
	PatientName         string
	PublicLabel         *string
	Status              string
	TargetDate          *string
	TicketOpenAt        *time.Time
	TicketOpenLabel     *string
	ScheduledAt         *time.Time
	ScheduledLocalDate  *string
	ScheduledLocalLabel *string
	ReferralExpiresDate *string
	NeedHelpBooking     bool
	LastSyncAt          *time.Time
}
