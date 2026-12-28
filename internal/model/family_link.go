package model

import "time"

const (
	LinkPending = "pending"
	LinkClaimed = "claimed"
	LinkActive  = "active"
	LinkRevoked = "revoked"
	LinkExpired = "expired"

	LevelViewBasic     = "VIEW_BASIC"
	LevelViewFull      = "VIEW_FULL"
	LevelManageLimited = "MANAGE_LIMITED"

	AuditInvite      = "invite"
	AuditClaim       = "claim"
	AuditApprove     = "approve"
	AuditReject      = "reject"
	AuditRevoke      = "revoke"
	AuditLeave       = "leave"
	AuditChangeLevel = "change_level"

	// Proposal Penanggung Jawab yang diputuskan juga masuk permission_audit (§12.6): sengketa
	// "siapa yang ubah dosis Ibu" harus terjawab dari database.
	AuditProposalApplied  = "proposal_applied"
	AuditProposalRejected = "proposal_rejected"
	AuditProposalExpired  = "proposal_expired"
)

// Keadaan kontak HP Patient untuk layar Observer (§9.4). Dipakai klien untuk menjelaskan layar
// kosong: hanya MISSED/UNREMINDED yang berbicara tentang dosis, keadaan di bawah ini tentang HP.
const (
	ContactOK          = "OK"
	ContactLost        = "CONTACT_LOST"     // HP aktif tidak mengirim kabar > 12 jam
	ContactNoDevice    = "NO_ACTIVE_DEVICE" // tidak ada HP aktif (logout / belum pernah login)
	ContactNeverSynced = "NEVER_SYNCED"     // Patient belum pernah sync sama sekali
)

type FamilyLink struct {
	ID              string     `gorm:"type:uuid;primaryKey" json:"id"`
	PatientID       string     `gorm:"type:uuid;not null" json:"patient_id"`
	ObserverID      *string    `gorm:"type:uuid" json:"observer_id"`
	InviteCodeHash  *string    `json:"-"`
	PermissionLevel string     `gorm:"not null;default:VIEW_BASIC" json:"permission_level"`
	Status          string     `gorm:"not null" json:"status"`
	ExpiresAt       *time.Time `json:"expires_at"`
	CreatedAt       time.Time  `gorm:"not null;default:now()" json:"created_at"`
	ActivatedAt       *time.Time `json:"activated_at"`
	RevokedAt         *time.Time `json:"revoked_at"`
	LastViewedAt      *time.Time `json:"last_viewed_at"`
	MutedWhileOffline bool       `gorm:"not null;default:false" json:"muted_while_offline"`
}

func (FamilyLink) TableName() string { return "family_links" }

// ActiveObserver adalah proyeksi ringkas relasi aktif untuk mengirim push per level izin.
type ActiveObserver struct {
	LinkID            string `gorm:"column:id"`
	ObserverID        string `gorm:"column:observer_id"`
	PermissionLevel   string `gorm:"column:permission_level"`
	MutedWhileOffline bool   `gorm:"column:muted_while_offline"`
}

type PermissionAudit struct {
	ID        string  `gorm:"type:uuid;primaryKey" json:"id"`
	LinkID    *string `gorm:"type:uuid" json:"link_id"`
	ActorID   *string `gorm:"type:uuid" json:"actor_id"`
	Action    string  `gorm:"not null" json:"action"`
	FromLevel *string `json:"from_level"`
	ToLevel   *string `json:"to_level"`
	// ProposalID terisi untuk aksi proposal_* (§12.6).
	ProposalID *string   `gorm:"type:uuid" json:"proposal_id"`
	At         time.Time `gorm:"not null;default:now()" json:"at"`
}

func (PermissionAudit) TableName() string { return "permission_audit" }

type InviteResponse struct {
	LinkID    string    `json:"link_id"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

type ClaimRequest struct {
	Code string `json:"code"`
}

// ClaimResult: balasan klaim untuk Observer. patient_name supaya Observer bisa memastikan dia
// mengklaim kode orang yang benar sebelum menunggu persetujuan.
type ClaimResult struct {
	LinkID      string `json:"link_id"`
	Status      string `json:"status"`
	PatientID   string `json:"patient_id"`
	PatientName string `json:"patient_name"`
}

type LinkActionRequest struct {
	LinkID string `json:"link_id"`
}

type SetLevelRequest struct {
	LinkID string `json:"link_id"`
	Level  string `json:"level"`
}

// ObserverView: satu baris "Siapa yang memantau saya" (§12.6) -- siapa, sejak kapan, level apa,
// dan kapan terakhir dia membuka data Patient.
type ObserverView struct {
	LinkID          string     `json:"link_id"`
	ObserverID      string     `json:"observer_id"`
	ObserverName    string     `json:"observer_name"`
	PermissionLevel string     `json:"permission_level"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	ActivatedAt     *time.Time `json:"activated_at"`
	LastViewedAt    *time.Time `json:"last_viewed_at"`
}

// ObservedPatientView: satu baris daftar "orang yang saya pantau" di sisi Observer (§12.7).
// Hanya relasi claimed/active -- relasi yang dicabut hilang diam-diam (§12.6).
type ObservedPatientView struct {
	LinkID          string     `json:"link_id"`
	PatientID       string     `json:"patient_id"`
	PatientName     string     `json:"patient_name"`
	PermissionLevel string     `json:"permission_level"`
	Status          string     `json:"status"`
	ActivatedAt     *time.Time `json:"activated_at"`
}
