package model

import "time"

const (
	RevokeLogout          = "logout"
	RevokeLogoutAll       = "logout_all"
	RevokeReplaced        = "replaced"
	RevokeRefreshReuse    = "refresh_reuse"
	RevokeDeviceMismatch  = "device_mismatch"
	RevokeAccountDeleted  = "account_deleted"
	RevokeMoved           = "moved"
	RevokePasswordChanged = "password_changed"
	RevokePasswordReset   = "password_reset"
)

type Session struct {
	ID           string    `gorm:"type:uuid;primaryKey"`
	UserID       string    `gorm:"type:uuid;not null;index"`
	User         *User     `gorm:"constraint:OnDelete:CASCADE"`
	DeviceID     string    `gorm:"type:uuid;not null;uniqueIndex:idx_session_active_device,where:revoked_at IS NULL"`
	Device       *Device   `gorm:"constraint:OnDelete:CASCADE"`
	CreatedAt    time.Time `gorm:"not null"`
	LastUsedAt   time.Time `gorm:"not null"`
	RevokedAt    *time.Time
	RevokeReason *string
}

type RefreshToken struct {
	ID        string    `gorm:"type:uuid;primaryKey"`
	SessionID string    `gorm:"type:uuid;not null;index"`
	Session   *Session  `gorm:"constraint:OnDelete:CASCADE"`
	TokenHash string    `gorm:"not null;uniqueIndex"`
	ExpiresAt time.Time `gorm:"not null"`
	UsedAt    *time.Time
	CreatedAt time.Time `gorm:"not null"`
	ParentID  *string   `gorm:"type:uuid"`
}
