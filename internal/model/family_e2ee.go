package model

import "time"

const (
	// FamilyKeyAlgoV1: Ed25519 identity signing + Tink HPKE (DHKEM_X25519_HKDF_SHA256 / AES-256-GCM).
	FamilyKeyAlgoV1 = "tink_hpke_x25519_ed25519_v1"

	Ed25519PublicKeyBytes = 32
	X25519PublicKeyBytes  = 32
	Ed25519SignatureBytes = 64
	MaxItemCipherBytes    = 8 * 1024
	MaxControlCipherBytes = 16 * 1024
)

// RegisterDeviceKeysRequest dikirim klien sekali (dan saat kunci berubah) ke POST /api/v1/devices/keys.
// Semua field []byte di-encode sebagai Base64 standar di JSON.
type RegisterDeviceKeysRequest struct {
	KeyAlgo            string `json:"key_algo"`
	Ed25519PublicKey   []byte `json:"ed25519_public_key"`
	X25519PublicKey    []byte `json:"x25519_public_key"`
	X25519PublicKeySig []byte `json:"x25519_public_key_sig"`
}

// FamilyLinkKey menyimpan Family Data Key (FDK) yang sudah dibungkus (wrapped) khusus untuk satu
// perangkat Observer pada satu key_version. Server tidak bisa membuka wrapped_fdk.
type FamilyLinkKey struct {
	LinkID           string    `gorm:"type:uuid;primaryKey" json:"link_id"`
	ObserverDeviceID string    `gorm:"type:uuid;primaryKey" json:"observer_device_id"`
	SenderDeviceID   string    `gorm:"type:uuid;not null" json:"sender_device_id"`
	KeyVersion       int       `gorm:"primaryKey" json:"key_version"`
	WrappedFDK       []byte    `gorm:"not null" json:"wrapped_fdk"`
	WrappedFDKSig    []byte    `gorm:"not null" json:"wrapped_fdk_sig"`
	CreatedAt        time.Time `gorm:"not null;default:now()" json:"created_at"`
}

func (FamilyLinkKey) TableName() string { return "family_link_keys" }

// UploadLinkKeyRequest dikirim Patient ke POST /api/v1/links/:id/keys setelah membungkus FDK
// memakai kunci publik X25519 perangkat Observer dan menandatanganinya dengan Ed25519 Patient.
type UploadLinkKeyRequest struct {
	KeyVersion       int    `json:"key_version"`
	ObserverDeviceID string `json:"observer_device_id"`
	WrappedFDK       []byte `json:"wrapped_fdk"`
	WrappedFDKSig    []byte `json:"wrapped_fdk_sig"`
}

// WrappedKeyEntry adalah kunci FDK terbungkus per key_version yang dikembalikan ke Observer.
type WrappedKeyEntry struct {
	SenderDeviceID   string `json:"sender_device_id"`
	SenderEd25519Pub []byte `json:"sender_ed25519_public_key"`
	WrappedFDK       []byte `json:"wrapped_fdk"`
	WrappedFDKSig    []byte `json:"wrapped_fdk_sig"`
}

// ObservedCryptoBundle disertakan di GET /observed/:id/today & /family/overview khusus untuk
// relasi VIEW_FULL / MANAGE_LIMITED.
type ObservedCryptoBundle struct {
	KeyAlgo             string                  `json:"key_algo"`
	PatientHasKeys      bool                    `json:"patient_has_keys"`
	PatientEd25519Pub   []byte                  `json:"patient_ed25519_public_key,omitempty"`
	WrappedKeys         map[int]WrappedKeyEntry `json:"wrapped_keys,omitempty"`
}

// EncryptedItemSecret menyimpan ciphertext detail obat per item_id (tidak diduplikasi per dosis).
type EncryptedItemSecret struct {
	KeyVersion       int    `json:"key_version"`
	EncryptedPayload []byte `json:"encrypted_payload"`
}

// ObserverDeviceKeyTarget merepresentasikan 1 perangkat Observer yang sudah punya kunci publik,
// beserta versi FDK yang sudah terbungkus untuk perangkat tersebut.
type ObserverDeviceKeyTarget struct {
	DeviceID         string     `json:"device_id"`
	DeviceName       *string    `json:"device_name,omitempty"`
	IsActive         bool       `json:"is_active"`
	KeyAlgo          string     `json:"key_algo"`
	Ed25519PublicKey []byte     `json:"ed25519_public_key"`
	X25519PublicKey  []byte     `json:"x25519_public_key"`
	X25519KeySig     []byte     `json:"x25519_public_key_sig"`
	KeysUpdatedAt    *time.Time `json:"keys_updated_at,omitempty"`
	WrappedVersions  []int      `json:"wrapped_versions"`
	SenderDeviceIDs  []string   `json:"sender_device_ids,omitempty"`
}

// FamilyKeyTarget merepresentasikan 1 relasi VIEW_FULL / MANAGE_LIMITED milik Patient yang berhak
// menerima FDK terbungkus (GET /api/v1/links/key-targets).
type FamilyKeyTarget struct {
	LinkID          string                    `json:"link_id"`
	ObserverID      string                    `json:"observer_id"`
	ObserverName    string                    `json:"observer_name"`
	PermissionLevel string                    `json:"permission_level"`
	Devices         []ObserverDeviceKeyTarget `json:"devices"`
}
