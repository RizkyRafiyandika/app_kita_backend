package model

import "time"

type SharedItem struct {
	ID          string    `gorm:"type:uuid;primaryKey" json:"id"`
	PatientID   string    `gorm:"type:uuid;not null;index" json:"patient_id"`
	Patient     *User     `gorm:"foreignKey:PatientID" json:"-"`
	PublicLabel *string   `json:"public_label"`
	IsActive    bool      `gorm:"not null;default:true" json:"is_active"`
	UpdatedAt   time.Time `gorm:"not null" json:"updated_at"`
}
