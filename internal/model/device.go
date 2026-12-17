package model

import "time"

type Device struct {
	ID                string      `gorm:"type:uuid;primaryKey" json:"id"`
	UserID            string      `gorm:"type:uuid;not null;index" json:"user_id"`
	User              *User       `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	FCMToken          *string     `gorm:"uniqueIndex:idx_device_token,where:fcm_token IS NOT NULL" json:"-"`
	AppVersion        string      `gorm:"type:varchar(32);not null" json:"app_version"`
	NotifEnabled      *bool       `json:"notif_enabled"`
	ExactAlarmAllowed *bool       `json:"exact_alarm_allowed"`
	Capabilities      StringArray `gorm:"type:text[];not null;default:'{}'" json:"capabilities"`
	IsActive           bool        `gorm:"not null" json:"is_active"`
	LastSeenAt         time.Time   `gorm:"not null" json:"last_seen_at"`
	DeviceName         *string     `gorm:"type:varchar(64)" json:"device_name"`
	KeyAlgo            *string     `json:"-"`
	Ed25519PublicKey   []byte      `json:"-"`
	X25519PublicKey    []byte      `json:"-"`
	X25519PublicKeySig []byte      `json:"-"`
	KeysUpdatedAt      *time.Time  `json:"-"`
}

const MaxDeviceNameRunes = 64

func (d *Device) DeviceNameOr(fallback string) string {
	if d != nil && d.DeviceName != nil && *d.DeviceName != "" {
		return *d.DeviceName
	}
	return fallback
}

const (
	CapabilityDeliveryState = "delivery_state"
)

type RegisterDeviceRequest struct {
	FCMToken          string   `json:"fcm_token"`
	AppVersion        string   `json:"app_version"`
	NotifEnabled      *bool    `json:"notif_enabled"`
	ExactAlarmAllowed *bool    `json:"exact_alarm_allowed"`
	Capabilities      []string `json:"capabilities"`
	DeviceName        *string  `json:"device_name"`
}

// Request DTO untuk kirim notifikasi uji ke satu device
type SendDeviceNotificationRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}
