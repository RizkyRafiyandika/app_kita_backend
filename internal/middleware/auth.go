package middleware

import (
	"app-kita/internal/authn"
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/gofiber/fiber/v3"
)

type principalKey struct{}

func RequireAuth(v authn.Verifier) fiber.Handler {
	return func(c fiber.Ctx) error {
		token, ok := bearerToken(c.Get(fiber.HeaderAuthorization))
		if !ok {
			return Unauthorized(c, "token_missing", "Header Authorization: Bearer <access_token> wajib diisi")
		}

		p, err := v.Verify(c.Context(), token)
		if err != nil {
			return authFailure(c, err)
		}

		if device := DeviceID(c); device != "" && device != p.DeviceID {
			return Unauthorized(c, "token_invalid", "Access token ini milik device lain")
		}

		fiber.Locals(c, principalKey{}, p)
		return c.Next()
	}
}

// SessionChecker memeriksa apakah sesi masih aktif di database.
type SessionChecker interface {
	CheckSession(ctx context.Context, sessionID string) error
}

// UserSessionChecker adalah ekstensi opsional (diimplementasikan cache.SessionCache) yang
// memanfaatkan userID untuk cache sesi aktif ber-versi (O(1) invalidation saat logout/revoke).
type UserSessionChecker interface {
	SessionChecker
	CheckUserSession(ctx context.Context, userID, sessionID string) error
}

// RequireActiveSession dipasang setelah RequireAuth di route yang mengubah data sensitif.
// JWT tetap sah sampai kedaluwarsa walaupun sesinya sudah dicabut; middleware ini menambah satu
// lookup (Redis cache -> DB) supaya logout / pencabutan berlaku seketika di route tersebut.
func RequireActiveSession(checker SessionChecker) fiber.Handler {
	userChecker, hasUserChecker := checker.(UserSessionChecker)
	return func(c fiber.Ctx) error {
		p := CurrentUser(c)
		if p.SessionID == "" {
			// RequireAuth belum dipasang di depan middleware ini: salah susun route.
			return Unauthorized(c, "token_missing", "Header Authorization: Bearer <access_token> wajib diisi")
		}
		var err error
		if hasUserChecker && p.UserID != "" {
			err = userChecker.CheckUserSession(c.Context(), p.UserID, p.SessionID)
		} else {
			err = checker.CheckSession(c.Context(), p.SessionID)
		}
		if err != nil {
			return authFailure(c, err)
		}
		return c.Next()
	}
}

func CurrentUser(c fiber.Ctx) authn.Principal {
	return fiber.Locals[authn.Principal](c, principalKey{})
}

// Unauthorized membalas 401 dengan WWW-Authenticate sesuai RFC 6750.
func Unauthorized(c fiber.Ctx, code, message string) error {
	c.Set(fiber.HeaderWWWAuthenticate, "Bearer")
	return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
		"status":  "error",
		"code":    code,
		"message": message,
	})
}

func authFailure(c fiber.Ctx, err error) error {
	if code, ok := authn.RevokedCode(err); ok {
		return Unauthorized(c, code, err.Error())
	}
	switch {
	case errors.Is(err, authn.ErrTokenExpired):
		return Unauthorized(c, "token_expired", err.Error())
	case errors.Is(err, authn.ErrTokenInvalid):
		return Unauthorized(c, "token_invalid", err.Error())
	}
	slog.Error("auth: gagal verifikasi token", "request_id", GetRequestID(c), "err", err)
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
		"status":  "error",
		"code":    "internal_error",
		"message": "Terjadi kesalahan di server",
	})
}

func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}
