package model

import "time"

type SharedItem struct {
	ID          string    `gorm:"type:uuid;primaryKey" json:"id"`
	PatientID   string    `gorm:"type:uuid;not null;index" json:"patient_id"`
	Patient     *User     `gorm:"foreignKey:PatientID" json:"-"`
	PublicLabel *string   `json:"public_label"`
	IsActive    bool      `gorm:"not null" json:"is_active"`
	Priority         *string   `gorm:"default:NORMAL" json:"priority,omitempty"`
	KeyVersion       *int      `json:"key_version,omitempty"`
	EncryptedPayload []byte    `json:"encrypted_payload,omitempty"`
	UpdatedAt        time.Time `gorm:"not null" json:"updated_at"`
}
