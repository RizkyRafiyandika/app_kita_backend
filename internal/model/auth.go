package model

import "time"

type RegisterRequest struct {
	Email       string `json:"email"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	AppVersion  string `json:"app_version"`
}

type LoginRequest struct {
	Identifier string `json:"identifier"`
	Email      string `json:"email"`
	Password   string `json:"password"`
	AppVersion string `json:"app_version"`
}

func (r *LoginRequest) LoginIdentifier() string {
	if r.Identifier != "" {
		return r.Identifier
	}
	return r.Email
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type TokenPair struct {
	TokenType        string    `json:"token_type"`
	AccessToken      string    `json:"access_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	ExpiresIn        int       `json:"expires_in"` // detik, untuk klien yang tidak mau parsing waktu
	RefreshToken     string    `json:"refresh_token"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
}

type AuthResponse struct {
	TokenPair
	User         *User             `json:"user"`
	DeviceActive bool              `json:"device_active"`
	ActiveDevice *ActiveDeviceInfo `json:"active_device"`
}

type ActiveDeviceInfo struct {
	DeviceName *string    `json:"device_name"`
	LastSeenAt *time.Time `json:"last_seen_at"`
}

type MeResponse struct {
	*User
	DeviceActive bool              `json:"device_active"`
	ActiveDevice *ActiveDeviceInfo `json:"active_device"`
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type DeleteAccountRequest struct {
	Password string `json:"password"`
}
