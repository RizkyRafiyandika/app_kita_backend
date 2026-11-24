package model

import "time"

// Purpose kode OTP email. Kode untuk satu purpose tidak bisa dipakai untuk purpose lain.
const (
	OTPVerifyEmail    = "verify_email"
	OTPResetPassword  = "reset_password"
	OTPDeviceTransfer = "device_transfer"
)

// EmailNoticeDeviceMoved: pemberitahuan (bukan kode) bahwa akun dipindahkan lewat kode email.
const EmailNoticeDeviceMoved = "device_moved"

// Status pengiriman di email_messages. sent/failed dari server; sisanya dari webhook penyedia.
const (
	EmailSent       = "sent"
	EmailFailed     = "failed"
	EmailDelivered  = "delivered"
	EmailBounced    = "bounced"
	EmailComplained = "complained"
)

// EmailOTP: satu kode yang pernah dikirim. Hanya hash-nya yang disimpan.
type EmailOTP struct {
	ID         string    `gorm:"type:uuid;primaryKey"`
	UserID     string    `gorm:"type:uuid;not null"`
	Purpose    string    `gorm:"not null"`
	CodeHash   string    `gorm:"not null"`
	Attempts   int       `gorm:"not null"`
	ExpiresAt  time.Time `gorm:"not null"`
	ConsumedAt *time.Time
	CreatedAt  time.Time `gorm:"not null"`
}

// EmailMessage: jejak satu email yang dikirim (tanpa alamat & isi).
type EmailMessage struct {
	ID                string  `gorm:"type:uuid;primaryKey"`
	UserID            *string `gorm:"type:uuid"`
	Purpose           string  `gorm:"not null"`
	Provider          string  `gorm:"not null"`
	ProviderMessageID *string
	Status            string `gorm:"not null"`
	Error             *string
	CreatedAt         time.Time `gorm:"not null"`
	UpdatedAt         time.Time `gorm:"not null"`
}

func (EmailOTP) TableName() string     { return "email_otps" }
func (EmailMessage) TableName() string { return "email_messages" }

type ConfirmEmailRequest struct {
	Code string `json:"code"`
}

type ForgotPasswordRequest struct {
	Email string `json:"email"`
}

type ResetPasswordRequest struct {
	Email       string `json:"email"`
	Code        string `json:"code"`
	NewPassword string `json:"new_password"`
}
