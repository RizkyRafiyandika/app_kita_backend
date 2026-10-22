package model

import "time"

const (
	DeliveryUnknown    = "UNKNOWN"
	DeliveryShown      = "SHOWN"
	DeliverySuppressed = "SUPPRESSED"

	OutcomeNone    = "NONE"
	OutcomeTaken   = "TAKEN"
	OutcomeSkipped = "SKIPPED"
	OutcomeSnoozed = "SNOOZED"

	StatusPending    = "PENDING"
	StatusTaken      = "TAKEN"
	StatusSkipped    = "SKIPPED"
	StatusMissed     = "MISSED"
	StatusUnreminded = "UNREMINDED"
	// StatusNoReport: jendela sudah tutup tapi HP belum mengirim kabar sejak itu, jadi server
	// belum tahu apa yang terjadi. Diturunkan reported_status(), bukan occurrence_status().
	StatusNoReport = "NO_REPORT"
)

type Occurrence struct {
	ID             string     `gorm:"type:uuid;primaryKey" json:"id"`
	PatientID      string     `gorm:"type:uuid;not null;index" json:"patient_id"`
	Patient        *User      `gorm:"foreignKey:PatientID" json:"-"`
	ItemID         string     `gorm:"type:uuid;not null" json:"item_id"` // OPAK, sengaja tanpa FK (§5.2)
	DueAt          time.Time  `gorm:"not null" json:"due_at"`
	WindowMin      int        `gorm:"not null;default:120" json:"window_min"`
	LocalLabel     string     `gorm:"not null" json:"local_label"`
	LocalDate      DateOnly   `gorm:"type:date;not null" json:"local_date"`
	DeliveryState  string     `gorm:"not null;default:UNKNOWN" json:"delivery_state"`
	FiredAt        *time.Time `json:"fired_at"`
	Outcome        string     `gorm:"not null;default:NONE" json:"outcome"`
	ActedAt        *time.Time `json:"acted_at"`
	NotifyObserver bool       `gorm:"not null;default:true" json:"notify_observer"`
	OriginDevice   string     `gorm:"type:uuid;not null" json:"origin_device"`
	Device         *Device    `gorm:"foreignKey:OriginDevice" json:"-"`
	ClientRev      int64      `gorm:"not null;default:0" json:"client_rev"`
}

// SweepCandidate: occurrence yang jendelanya sudah lewat dan belum ditimbang sweeper (§12.5).
// Status dari reported_status() -- occurrence_status() ditambah kesegaran data (NO_REPORT kalau
// HP belum sync sejak jendela tutup). CanReport = device asalnya mendukung
// CapabilityDeliveryState (§9.4).
type SweepCandidate struct {
	ID              string     `gorm:"column:id"`
	PatientID       string     `gorm:"column:patient_id"`
	PatientName     string     `gorm:"column:patient_name"`
	LocalLabel      string     `gorm:"column:local_label"`
	DueAt           time.Time  `gorm:"column:due_at"`
	WindowMin       int        `gorm:"column:window_min"`
	NotifyObserver  bool       `gorm:"column:notify_observer"`
	Status          string     `gorm:"column:status"`
	CanReport       bool       `gorm:"column:can_report"`
	ActedAt         *time.Time `gorm:"column:acted_at"`
	SyncRequestedAt *time.Time `gorm:"column:sync_requested_at"`
	LastSyncAt      *time.Time `gorm:"column:last_sync_at"`
}

// ClosedAt: saat jendela dosis tutup.
func (c *SweepCandidate) ClosedAt() time.Time {
	return c.DueAt.Add(time.Duration(c.WindowMin) * time.Minute)
}

// ObservedOccurrence: satu occurrence seperti dilihat Observer. Status dihitung oleh
// occurrence_status() saat dibaca (§6.1); public_label dari shared_items milik patient yang sama.
type ObservedOccurrence struct {
	ID          string    `gorm:"column:id"`
	ItemID      string    `gorm:"column:item_id"`
	DueAt       time.Time `gorm:"column:due_at"`
	LocalLabel  string    `gorm:"column:local_label"`
	LocalDate   DateOnly  `gorm:"column:local_date"`
	Status      string    `gorm:"column:status"`
	PublicLabel *string   `gorm:"column:public_label"`
}
