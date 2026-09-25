package model

import (
	"time"

	"gorm.io/gorm"
)

// TemplateModel adalah contoh struktur model/entitas.
// Ganti nama struct dan field sesuai kebutuhan entitas Anda.
type TemplateModel struct {
	ID        uint           `gorm:"primaryKey" json:"id"`
	Name      string         `gorm:"type:varchar(100);not null" json:"name"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

// Request DTO untuk create data
type CreateTemplateRequest struct {
	Name string `json:"name"`
}

// Request DTO untuk update data
type UpdateTemplateRequest struct {
	Name string `json:"name"`
}
