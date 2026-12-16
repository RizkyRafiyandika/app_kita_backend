package model

import "time"

type User struct {
	ID           string  `gorm:"type:uuid;primaryKey" json:"id"`
	Email        string  `gorm:"not null;uniqueIndex" json:"email"`
	Username     *string `gorm:"type:text" json:"username,omitempty"`
	PasswordHash string  `gorm:"not null" json:"-"`
	DisplayName  string  `gorm:"type:varchar(100)" json:"display_name"`
	// EmailVerifiedAt: null = email belum dibuktikan milik pengguna (belum bisa lupa password).
	EmailVerifiedAt *time.Time `json:"email_verified_at"`
	CreatedAt       time.Time  `gorm:"not null" json:"created_at"`
	HorizonUntil    *time.Time `json:"-"`
	LastSyncAt      *time.Time `json:"-"`
	AlertsReadAt    *time.Time `json:"-"`
	ManagePinHash   *string    `json:"-"`
	ManagePinSetAt  *time.Time `json:"-"`
	DeletedAt       *time.Time `json:"-"`
}
