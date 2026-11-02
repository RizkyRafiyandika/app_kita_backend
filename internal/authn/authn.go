package authn

import (
	"context"
	"errors"
	"time"
)

var (
	ErrTokenInvalid = errors.New("sesi tidak berlaku, silakan login ulang")
	ErrTokenExpired = errors.New("access token kedaluwarsa, lakukan refresh")

	ErrSessionMoved           error = &revokedError{code: "session_moved", msg: "akun dipindahkan ke HP lain, silakan login ulang"}
	ErrSessionPasswordChanged error = &revokedError{code: "session_password_changed", msg: "password akun diganti, silakan login ulang dengan password baru"}
	ErrTokenReused            error = &revokedError{code: "token_reused", msg: "refresh token sudah pernah dipakai, sesi dihentikan demi keamanan"}
)

type revokedError struct {
	code string
	msg  string
}

func (e *revokedError) Error() string { return e.msg }
func (e *revokedError) Unwrap() error { return ErrTokenInvalid }

func RevokedCode(err error) (code string, ok bool) {
	var re *revokedError
	if errors.As(err, &re) {
		return re.code, true
	}
	return "", false
}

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
