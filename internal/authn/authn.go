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

type Principal struct {
	UserID    string
	SessionID string
	DeviceID  string
}
type Verifier interface {
	Verify(ctx context.Context, token string) (Principal, error)
}

type Issuer interface {
	Issue(p Principal, now time.Time) (token string, expiresAt time.Time, err error)
}
