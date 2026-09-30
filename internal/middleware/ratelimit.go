package middleware

import (
	"app-kita/internal/service"
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
)

// Penyimpanan limiter ada di memori proses: cukup untuk satu instance. Kalau nanti API jalan
// lebih dari satu instance, pasang Storage bersama (Redis / Postgres) di sini.
//
// Di balik reverse proxy, c.IP() adalah IP proxy. Set fiber.Config.TrustProxy + ProxyHeader
// saat deploy supaya limit per IP tidak berlaku untuk semua user sekaligus.

// LimitByIP membatasi jumlah request per IP dalam satu jendela waktu.
func LimitByIP(max int, window time.Duration) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:          max,
		Expiration:   window,
		KeyGenerator: func(c fiber.Ctx) string { return "ip:" + c.IP() },
		LimitReached: tooManyRequests,
	})
}

// LimitFailedLoginByEmail hanya menghitung percobaan gagal per email. Melindungi satu akun dari
// tebak password yang tersebar ke banyak IP. Login sukses tidak mengurangi jatah.
func LimitFailedLoginByEmail(max int, window time.Duration) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:                    max,
		Expiration:             window,
		SkipSuccessfulRequests: true,
		KeyGenerator: func(c fiber.Ctx) string {
			var body struct {
				Email string `json:"email"`
			}
			_ = json.Unmarshal(c.Body(), &body)
			return "email:" + service.NormalizeEmail(body.Email)
		},
		LimitReached: tooManyRequests,
	})
}

func tooManyRequests(c fiber.Ctx) error {
	return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
		"status":  "error",
		"code":    "rate_limited",
		"message": "Terlalu banyak percobaan, coba lagi beberapa saat lagi",
	})
}
