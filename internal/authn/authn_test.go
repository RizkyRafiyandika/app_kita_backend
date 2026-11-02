package authn

import (
	"errors"
	"testing"
)

// Error alasan pencabutan tetap dikenali sebagai ErrTokenInvalid (kompatibel dengan kode lama),
// dan membawa kode 401 khususnya.
func TestRevokedErrors(t *testing.T) {
	cases := map[error]string{
		ErrSessionMoved:           "session_moved",
		ErrSessionPasswordChanged: "session_password_changed",
		ErrTokenReused:            "token_reused",
	}
	for err, want := range cases {
		if !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("%v harus errors.Is ErrTokenInvalid", err)
		}
		if got, ok := RevokedCode(err); !ok || got != want {
			t.Errorf("RevokedCode(%v) = %q,%v, mau %q", err, got, ok, want)
		}
	}
	if _, ok := RevokedCode(ErrTokenInvalid); ok {
		t.Error("ErrTokenInvalid biasa tidak punya kode khusus")
	}
}
