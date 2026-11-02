package model

import "time"

type DeviceTransfer struct {
	ID                 string    `gorm:"type:uuid;primaryKey"`
	UserID             string    `gorm:"type:uuid;not null"`
	FromDeviceID       string    `gorm:"type:uuid;not null"`
	ToDeviceID         string    `gorm:"type:uuid;not null"`
	Status             string    `gorm:"not null"`
	AutoApproveAt      time.Time `gorm:"not null"`
	CreatedAt          time.Time `gorm:"not null"`
	ResolvedAt         *time.Time
	RecipientPublicKey *string
}

func (DeviceTransfer) TableName() string { return "device_transfers" }

type DeviceTransferPackage struct {
	TransferID string    `gorm:"type:uuid;primaryKey"`
	Payload    []byte    `gorm:"not null"`
	CreatedAt  time.Time `gorm:"not null"`
}

func (DeviceTransferPackage) TableName() string { return "device_transfer_packages" }

const (
	TransferPending   = "pending"
	TransferCompleted = "completed"
	TransferRejected  = "rejected"
	TransferCancelled = "cancelled"
)

type TransferView struct {
	ID            string            `json:"id"`
	Status        string            `json:"status"`
	FromDevice    *ActiveDeviceInfo `json:"from_device"`
	ToDevice      TransferToDevice  `json:"to_device"`
	AutoApproveAt time.Time         `json:"auto_approve_at"`
	CreatedAt     time.Time         `json:"created_at"`
	ResolvedAt    *time.Time        `json:"resolved_at"`
	PublicKey     *string           `json:"public_key"`
	HasPackage    bool              `json:"has_package"`
}

type TransferPackageResponse struct {
	Package string `json:"package"`
}

type TransferToDevice struct {
	DeviceName *string `json:"device_name"`
}

type IncomingTransferResponse struct {
	Transfer *TransferView `json:"transfer"`
}
