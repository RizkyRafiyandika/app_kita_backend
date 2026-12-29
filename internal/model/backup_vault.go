package model

import "time"

const (
	// MaxBackupVaultBytes: batas ukuran brankas cadangan terenkripsi (2 MiB, sama seperti paket AKT2).
	MaxBackupVaultBytes = 2 << 20

	RecoveryStatusPending  = "pending"
	RecoveryStatusApproved = "approved"
	RecoveryStatusRejected = "rejected"
	RecoveryStatusExpired  = "expired"
)

// UserBackupVault menyimpan 1 snapshot terenkripsi (AES-256-GCM dari gzip MedicinePackager) per akun.
type UserBackupVault struct {
	UserID           string    `gorm:"type:uuid;primaryKey" json:"user_id"`
	FormatVersion    int       `gorm:"not null;default:1" json:"format_version"`
	KeyVersion       int       `gorm:"not null;default:1" json:"key_version"`
	EncryptedPayload []byte    `gorm:"not null" json:"encrypted_payload"`
	ItemCount        int       `gorm:"not null;default:0" json:"item_count"`
	ControlCount     int       `gorm:"not null;default:0" json:"control_count"`
	SourceDeviceID   *string   `gorm:"type:uuid" json:"source_device_id,omitempty"`
	UpdatedAt        time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

func (UserBackupVault) TableName() string { return "user_backup_vaults" }

// BackupRecoveryGuardian menyimpan salinan Backup Key terbungkus HPKE X25519 untuk perangkat
// Observer terpercaya (VIEW_FULL / MANAGE_LIMITED) sebagai Kontak Pemulihan Keluarga.
type BackupRecoveryGuardian struct {
	LinkID              string    `gorm:"type:uuid;primaryKey" json:"link_id"`
	ObserverDeviceID    string    `gorm:"type:uuid;primaryKey" json:"observer_device_id"`
	KeyVersion          int       `gorm:"primaryKey" json:"key_version"`
	SenderDeviceID      *string   `gorm:"type:uuid" json:"sender_device_id,omitempty"`
	WrappedBackupKey    []byte    `gorm:"not null" json:"wrapped_backup_key"`
	WrappedBackupKeySig []byte    `gorm:"not null" json:"wrapped_backup_key_sig"`
	UpdatedAt           time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

func (BackupRecoveryGuardian) TableName() string { return "backup_recovery_guardians" }

// BackupRecoveryRequest mencatat permintaan bantuan pemulihan dari HP baru Patient ke Guardian.
type BackupRecoveryRequest struct {
	ID                    string     `gorm:"type:uuid;primaryKey" json:"id"`
	UserID                string     `gorm:"type:uuid;not null" json:"user_id"`
	RequesterDeviceID     string     `gorm:"type:uuid;not null" json:"requester_device_id"`
	LinkID                string     `gorm:"type:uuid;not null" json:"link_id"`
	GuardianUserID        string     `gorm:"type:uuid;not null" json:"guardian_user_id"`
	KeyVersion            int        `gorm:"not null" json:"key_version"`
	Status                string     `gorm:"not null" json:"status"`
	RewrappedBackupKey    []byte     `json:"rewrapped_backup_key,omitempty"`
	RewrappedBackupKeySig []byte     `json:"rewrapped_backup_key_sig,omitempty"`
	GuardianDeviceID      *string    `gorm:"type:uuid" json:"guardian_device_id,omitempty"`
	ExpiresAt             time.Time  `gorm:"not null" json:"expires_at"`
	CreatedAt             time.Time  `gorm:"not null;default:now()" json:"created_at"`
	ResolvedAt            *time.Time `json:"resolved_at,omitempty"`
}

func (BackupRecoveryRequest) TableName() string { return "backup_recovery_requests" }

// ---- Request & Response DTOs ----

type PutBackupVaultRequest struct {
	FormatVersion    int    `json:"format_version"`
	KeyVersion       int    `json:"key_version"`
	EncryptedPayload []byte `json:"encrypted_payload"`
	ItemCount        int    `json:"item_count"`
	ControlCount     int    `json:"control_count"`
}

type BackupGuardianSummary struct {
	LinkID       string `json:"link_id"`
	ObserverID   string `json:"observer_id"`
	ObserverName string `json:"observer_name"`
	Ready        bool   `json:"ready"`
}

type BackupVaultMeta struct {
	Exists        bool                    `json:"exists"`
	FormatVersion int                     `json:"format_version,omitempty"`
	KeyVersion    int                     `json:"key_version,omitempty"`
	ItemCount     int                     `json:"item_count,omitempty"`
	ControlCount  int                     `json:"control_count,omitempty"`
	UpdatedAt     *time.Time              `json:"updated_at,omitempty"`
	Guardians     []BackupGuardianSummary `json:"guardians"`
}

type BackupVaultDownload struct {
	FormatVersion    int       `json:"format_version"`
	KeyVersion       int       `json:"key_version"`
	EncryptedPayload []byte    `json:"encrypted_payload"`
	ItemCount        int       `json:"item_count"`
	ControlCount     int       `json:"control_count"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type UploadGuardianKeyRequest struct {
	LinkID              string `json:"link_id"`
	ObserverDeviceID    string `json:"observer_device_id"`
	KeyVersion          int    `json:"key_version"`
	WrappedBackupKey    []byte `json:"wrapped_backup_key"`
	WrappedBackupKeySig []byte `json:"wrapped_backup_key_sig"`
}

type CreateRecoveryRequestBody struct {
	LinkID string `json:"link_id"`
}

type ApproveRecoveryRequestBody struct {
	RewrappedBackupKey    []byte `json:"rewrapped_backup_key"`
	RewrappedBackupKeySig []byte `json:"rewrapped_backup_key_sig"`
}

type IncomingRecoveryRequestView struct {
	ID                     string    `json:"id"`
	LinkID                 string    `json:"link_id"`
	PatientID              string    `json:"patient_id"`
	PatientName            string    `json:"patient_name"`
	KeyVersion             int       `json:"key_version"`
	RequesterDeviceID      string    `json:"requester_device_id"`
	RequesterDeviceName    string    `json:"requester_device_name"`
	RequesterEd25519PubKey []byte    `json:"requester_ed25519_public_key"`
	RequesterX25519PubKey  []byte    `json:"requester_x25519_public_key"`
	RequesterX25519Sig     []byte    `json:"requester_x25519_public_key_sig"`
	SenderDeviceID         string    `json:"sender_device_id"`
	SenderEd25519PubKey    []byte    `json:"sender_ed25519_public_key"`
	WrappedBackupKey       []byte    `json:"wrapped_backup_key"`
	WrappedBackupKeySig    []byte    `json:"wrapped_backup_key_sig"`
	CreatedAt              time.Time `json:"created_at"`
	ExpiresAt              time.Time `json:"expires_at"`
}

type OutgoingRecoveryRequestView struct {
	ID                    string     `json:"id"`
	LinkID                string     `json:"link_id"`
	GuardianUserID        string     `json:"guardian_user_id"`
	GuardianName          string     `json:"guardian_name"`
	KeyVersion            int        `json:"key_version"`
	Status                string     `json:"status"`
	RewrappedBackupKey    []byte     `json:"rewrapped_backup_key,omitempty"`
	RewrappedBackupKeySig []byte     `json:"rewrapped_backup_key_sig,omitempty"`
	GuardianDeviceID      *string    `json:"guardian_device_id,omitempty"`
	GuardianEd25519PubKey []byte     `json:"guardian_ed25519_public_key,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	ExpiresAt             time.Time  `json:"expires_at"`
	ResolvedAt            *time.Time `json:"resolved_at,omitempty"`
}
