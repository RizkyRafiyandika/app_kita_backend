package model

import "time"

type User struct {
	ID           string     `gorm:"type:uuid;primaryKey" json:"id"`
	Email        string     `gorm:"not null;uniqueIndex" json:"email"`
	PasswordHash string     `gorm:"not null" json:"-"`
	DisplayName  string     `gorm:"type:varchar(100)" json:"display_name"`
	CreatedAt    time.Time  `gorm:"not null" json:"created_at"`
	HorizonUntil *time.Time `json:"-"`
	LastSyncAt   *time.Time `json:"-"`
	// PIN step-up Penanggung Jawab (§6.4). NULL = fitur MANAGE_LIMITED nonaktif untuk user ini.
	ManagePinHash  *string    `json:"-"`
	ManagePinSetAt *time.Time `json:"-"`
	// Terisi = akun dihapus (§12.6). Tidak bisa login; data dihapus permanen setelah 30 hari.
	DeletedAt *time.Time `json:"-"`
}
