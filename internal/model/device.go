package model

import "time"

// Device adalah HP yang terdaftar untuk menerima push FCM.
// ID dibuat oleh klien (UUID) sekali per instalasi, dikirim saat login, lalu melekat ke sesi.
type Device struct {
	ID     string `gorm:"type:uuid;primaryKey" json:"id"`
	UserID string `gorm:"type:uuid;not null;index" json:"user_id"`
	User   *User  `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	// Unik: tanpa ini, alert bisa mendarat di HP bekas yang sudah dipakai orang lain.
	FCMToken          *string `gorm:"uniqueIndex:idx_device_token,where:fcm_token IS NOT NULL" json:"-"`
	AppVersion        string  `gorm:"type:varchar(32);not null" json:"app_version"`
	NotifEnabled      *bool   `json:"notif_enabled"`
	ExactAlarmAllowed *bool   `json:"exact_alarm_allowed"`
	// Capabilities: fitur yang didukung versi app ini (§5.2, §9.4). Sweeper hanya menyimpulkan
	// MISSED/UNREMINDED untuk occurrence dari device yang mendukung CapabilityDeliveryState.
	Capabilities StringArray `gorm:"type:text[];not null;default:'{}'" json:"capabilities"`
	IsActive     bool        `gorm:"not null" json:"is_active"`
	LastSeenAt   time.Time   `gorm:"not null" json:"last_seen_at"`
}

// Capability yang dikenal server.
const (
	// CapabilityDeliveryState: app mencatat delivery_state + fired_at sebelum menampilkan alarm
	// (§14.3), jadi MISSED dan UNREMINDED bisa dibedakan dengan jujur.
	CapabilityDeliveryState = "delivery_state"
)

// Request DTO untuk registrasi / refresh token device.
// Tidak ada field id: device selalu device milik sesi yang sedang login.
type RegisterDeviceRequest struct {
	FCMToken          string   `json:"fcm_token"`
	AppVersion        string   `json:"app_version"`
	NotifEnabled      *bool    `json:"notif_enabled"`
	ExactAlarmAllowed *bool    `json:"exact_alarm_allowed"`
	Capabilities      []string `json:"capabilities"`
}

// Request DTO untuk kirim notifikasi uji ke satu device
type SendDeviceNotificationRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}
