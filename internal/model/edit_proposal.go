package model

import (
	"encoding/json"
	"time"
)

// Status edit_proposals (§5.2).
const (
	ProposalPending   = "pending"
	ProposalApplied   = "applied"
	ProposalRejected  = "rejected"
	ProposalCancelled = "cancelled"
	ProposalExpired   = "expired"

	// Field yang boleh diubah lewat proposal (§6.4) -- hanya tiga, bukan nama/foto/hapus obat.
	FieldScheduleTimes = "SCHEDULE_TIMES"
	FieldDosageNote    = "DOSAGE_NOTE"
	FieldStockCount    = "STOCK_COUNT"
)

// proposalTTL: proposal yang tidak dikonfirmasi dalam waktu ini -> expired, bukan auto-apply (§6.4).
const ProposalTTL = 48 * time.Hour

// EditProposal adalah satu usulan perubahan dari Penanggung Jawab (§6.4). Server menyimpan niat;
// HP Patient yang menerapkan.
type EditProposal struct {
	ID            string          `gorm:"type:uuid;primaryKey" json:"id"`
	PatientID     string          `gorm:"type:uuid;not null" json:"patient_id"`
	LinkID        string          `gorm:"type:uuid;not null" json:"link_id"`
	ProposedBy    string          `gorm:"type:uuid;not null" json:"proposed_by"`
	ItemID        string          `gorm:"type:uuid;not null" json:"item_id"`
	Field         string          `gorm:"not null" json:"field"`
	ProposedValue json.RawMessage `gorm:"type:jsonb;serializer:json;not null" json:"proposed_value"`
	Status        string          `gorm:"not null;default:pending" json:"status"`
	CreatedAt     time.Time       `gorm:"not null;default:now()" json:"created_at"`
	ExpiresAt     time.Time       `gorm:"not null" json:"expires_at"`
	ResolvedAt    *time.Time      `json:"resolved_at"`
}

func (EditProposal) TableName() string { return "edit_proposals" }

// PinAttempt mencatat tiap percobaan verifikasi manage_pin (§12.6). Baris sukses & gagal keduanya
// disimpan: audit butuh tahu proposal mana lolos PIN kapan.
type PinAttempt struct {
	ID          string    `gorm:"type:uuid;primaryKey" json:"id"`
	PatientID   string    `gorm:"type:uuid;not null" json:"patient_id"`
	ActorID     string    `gorm:"type:uuid;not null" json:"actor_id"`
	Succeeded   bool      `gorm:"not null" json:"succeeded"`
	AttemptedAt time.Time `gorm:"not null;default:now()" json:"attempted_at"`
}

func (PinAttempt) TableName() string { return "pin_attempts" }

// --- DTO ---

// SetManagePinRequest: Patient mengaktifkan/mengganti PIN.
type SetManagePinRequest struct {
	Pin string `json:"pin"`
}

// CreateProposalRequest: Penanggung Jawab mengajukan perubahan + PIN. proposed_by diambil dari
// token; patient_id & link_id diturunkan dari link; field divalidasi.
type CreateProposalRequest struct {
	ID            string          `json:"id"`      // UUIDv7 dari klien
	LinkID        string          `json:"link_id"` // relasi MANAGE_LIMITED yang dipakai
	ItemID        string          `json:"item_id"`
	Field         string          `json:"field"`
	ProposedValue json.RawMessage `json:"proposed_value"`
	Pin           string          `json:"pin"`
}
