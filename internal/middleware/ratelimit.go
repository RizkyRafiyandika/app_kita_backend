package middleware

import (
	"app-kita/internal/service"
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
)

// Penghitung limiter disimpan di tempat yang ditentukan `store`. Kalau nil, limiter memakai
// penyimpanan memori bawaannya: cukup untuk satu instance, tapi tidak dibagi antar-instance dan
// hilang saat restart. Suntikkan storage bersama (Redis -- lihat config.LoadRateLimitStorage)
// untuk deploy multi-instance.
//
// `scope` memberi awalan unik pada kunci penghitung. Dengan storage memori lama, tiap
// limiter.New() punya penyimpanan terpisah sehingga mustahil tabrakan; begitu banyak limiter
// berbagi SATU Redis, dua endpoint yang sama-sama membatasi per IP (mis. /register dan /login)
// akan berbagi penghitung kalau kuncinya sama persis. `scope` mencegah itu.
//
// Di balik reverse proxy, c.IP() adalah IP proxy. Set fiber.Config.TrustProxy + ProxyHeader
// saat deploy supaya limit per IP tidak berlaku untuk semua user sekaligus.

// LimitByIP membatasi jumlah request per IP dalam satu jendela waktu.
func LimitByIP(scope string, max int, window time.Duration, store fiber.Storage) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:          max,
		Expiration:   window,
		Storage:      store, // nil -> limiter pakai storage memori bawaan
		KeyGenerator: func(c fiber.Ctx) string { return scope + ":ip:" + c.IP() },
		LimitReached: tooManyRequests,
	})
}

// LimitFailedLoginByEmail hanya menghitung percobaan gagal per email. Melindungi satu akun dari
// tebak password yang tersebar ke banyak IP. Login sukses tidak mengurangi jatah.
func LimitFailedLoginByEmail(scope string, max int, window time.Duration, store fiber.Storage) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:                    max,
		Expiration:             window,
		Storage:                store, // nil -> limiter pakai storage memori bawaan
		SkipSuccessfulRequests: true,
		KeyGenerator: func(c fiber.Ctx) string {
			var body struct {
				Email string `json:"email"`
			}
			_ = json.Unmarshal(c.Body(), &body)
			return scope + ":email:" + service.NormalizeEmail(body.Email)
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
