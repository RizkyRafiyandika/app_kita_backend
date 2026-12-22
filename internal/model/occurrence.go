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
	Outcome              string     `gorm:"not null;default:NONE" json:"outcome"`
	ActedAt              *time.Time `json:"acted_at"`
	SnoozedUntil         *time.Time `json:"snoozed_until,omitempty"`
	NotifyObserver       bool       `gorm:"not null" json:"notify_observer"`
	OriginDevice         string     `gorm:"type:uuid;not null" json:"origin_device"`
	Device               *Device    `gorm:"foreignKey:OriginDevice" json:"-"`
	ClientRev            int64      `gorm:"not null;default:0" json:"client_rev"`
	ObserverRemindCount  int        `gorm:"not null;default:0" json:"-"`
	ObserverNextRemindAt *time.Time `json:"-"`
}

type SweepCandidate struct {
	ID              string     `gorm:"column:id"`
	PatientID       string     `gorm:"column:patient_id"`
	PatientName     string     `gorm:"column:patient_name"`
	ItemLabel       string     `gorm:"column:item_label"`
	Priority        string     `gorm:"column:priority"`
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

func (c *SweepCandidate) ClosedAt() time.Time {
	return c.DueAt.Add(time.Duration(c.WindowMin) * time.Minute)
}

type ObservedOccurrence struct {
	ID           string     `gorm:"column:id"`
	ItemID       string     `gorm:"column:item_id"`
	DueAt        time.Time  `gorm:"column:due_at"`
	LocalLabel   string     `gorm:"column:local_label"`
	LocalDate    DateOnly   `gorm:"column:local_date"`
	Status       string     `gorm:"column:status"`
	PublicLabel  *string    `gorm:"column:public_label"`
	Priority     string     `gorm:"column:priority"`
	SnoozedUntil *time.Time `gorm:"column:snoozed_until"`
	ItemActive   bool       `gorm:"column:item_active"`
}

// DueReminderCandidate: occurrence aktif (dalam jendela dosis) yang siap dikirimkan pengingatnya
// ke Observer berdasarkan urgensi (NORMAL 1x, IMPORTANT maks 6x/10m, URGENT maks 12x/5m).
type DueReminderCandidate struct {
	ID                   string     `gorm:"column:id"`
	PatientID            string     `gorm:"column:patient_id"`
	PatientName          string     `gorm:"column:patient_name"`
	ItemID               string     `gorm:"column:item_id"`
	ItemLabel            string     `gorm:"column:item_label"`
	Priority             string     `gorm:"column:priority"`
	KeyVersion           *int       `gorm:"column:key_version"`
	EncryptedPayload     []byte     `gorm:"column:encrypted_payload"`
	LocalLabel           string     `gorm:"column:local_label"`
	DueAt                time.Time  `gorm:"column:due_at"`
	WindowMin            int        `gorm:"column:window_min"`
	SnoozedUntil         *time.Time `gorm:"column:snoozed_until"`
	LastSyncAt           *time.Time `gorm:"column:last_sync_at"`
	ObserverRemindCount  int        `gorm:"column:observer_remind_count"`
	ObserverNextRemindAt *time.Time `gorm:"column:observer_next_remind_at"`
	SlotIndex            int        `gorm:"column:slot_index"`
	SlotTotal            int        `gorm:"column:slot_total"`
}

func (c *DueReminderCandidate) ClosedAt() time.Time {
	return c.DueAt.Add(time.Duration(c.WindowMin) * time.Minute)
}
