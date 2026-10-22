package model

import "time"

type RegisterRequest struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	AppVersion  string `json:"app_version"`
}

type LoginRequest struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	AppVersion string `json:"app_version"`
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
	User *User `json:"user"`
	// DeviceActive=false: akun ini sudah aktif di HP lain (§12.4). Tanyakan "Pindahkan pengingat
	// ke HP ini?", lalu panggil POST /devices/activate kalau pengguna setuju.
	DeviceActive bool `json:"device_active"`
}

type DeleteAccountRequest struct {
	Password string `json:"password"`
}
