// Package authn adalah kontrak identitas antara lapisan auth dan sisa aplikasi. Handler dan
// middleware hanya mengenal Principal dan Verifier, tidak pernah tahu format tokennya, jadi
// cara verifikasi bisa diganti (mis. service lain memverifikasi lewat JWKS) tanpa menyentuh
// logika bisnis.
package authn

import (
	"context"
	"errors"
	"time"
)

var (
	ErrTokenInvalid = errors.New("sesi tidak berlaku, silakan login ulang")
	ErrTokenExpired = errors.New("access token kedaluwarsa, lakukan refresh")
)

// Principal adalah identitas pemanggil yang sudah terverifikasi. Isinya sama persis dengan
// klaim access token: sub, sid, did.
type Principal struct {
	UserID    string
	SessionID string
	DeviceID  string
}

// Verifier memverifikasi access token dan mengembalikan identitas pemiliknya.
type Verifier interface {
	Verify(ctx context.Context, token string) (Principal, error)
}

// Issuer menerbitkan access token untuk satu sesi.
type Issuer interface {
	Issue(p Principal, now time.Time) (token string, expiresAt time.Time, err error)
}
