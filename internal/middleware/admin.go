package middleware

import (
	"crypto/subtle"
	"os"

	"github.com/gofiber/fiber/v3"
)

const HeaderXAdminKey = "X-Admin-Key"

// RequireAdminKey menjaga endpoint admin (mis. /admin/reliability) dengan kunci statis dari env
// ADMIN_API_KEY. PRD belum punya model akun admin (§22 out of scope), jadi ini pengaman minimal
// namun fail-CLOSED: kalau ADMIN_API_KEY tidak diset, semua akses admin ditolak -- endpoint
// sensitif tidak boleh terbuka hanya karena lupa konfigurasi.
//
// Perbandingan memakai subtle.ConstantTimeCompare supaya tidak bocor lewat timing.
func RequireAdminKey() fiber.Handler {
	expected := os.Getenv("ADMIN_API_KEY")
	return func(c fiber.Ctx) error {
		if expected == "" {
			return forbiddenAdmin(c, "endpoint admin dinonaktifkan (ADMIN_API_KEY belum diset)")
		}
		got := c.Get(HeaderXAdminKey)
		if got == "" {
			// Mendukung header standar Prometheus (`authorization: { type: Bearer, credentials: ... }`).
			got, _ = bearerToken(c.Get(fiber.HeaderAuthorization))
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			return forbiddenAdmin(c, "kunci admin tidak valid")
		}
		return c.Next()
	}
}

func forbiddenAdmin(c fiber.Ctx, msg string) error {
	return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
		"status":  "error",
		"code":    "admin_forbidden",
		"message": msg,
	})
}
