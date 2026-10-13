package middleware

import (
	"app-kita/internal/ratelimit"
	"app-kita/internal/service"
	"encoding/json"
	"log"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
)

func LimitByIP(limiter ratelimit.Limiter, scope string, rule ratelimit.Rule) fiber.Handler {
	return func(c fiber.Ctx) error {
		key := scope + ":ip:" + c.IP()
		d, err := limiter.Allow(c.Context(), key, rule)
		if err != nil {
			log.Printf("ratelimit: %s: Redis error, fail-open: %v", scope, err)
			return c.Next()
		}
		if !d.Allowed {
			return tooManyRequests(c, d.RetryAfter)
		}
		return c.Next()
	}
}

func LimitByUser(limiter ratelimit.Limiter, scope string, rule ratelimit.Rule) fiber.Handler {
	return func(c fiber.Ctx) error {
		userID := CurrentUser(c).UserID
		if userID == "" {
			log.Printf("ratelimit: %s: user id kosong (RequireAuth belum dipasang?), fail-open", scope)
			return c.Next()
		}
		key := scope + ":user:" + userID
		d, err := limiter.Allow(c.Context(), key, rule)
		if err != nil {
			log.Printf("ratelimit: %s: Redis error, fail-open: %v", scope, err)
			return c.Next()
		}
		if !d.Allowed {
			return tooManyRequests(c, d.RetryAfter)
		}
		return c.Next()
	}
}

func LimitFailedLoginByEmail(limiter ratelimit.Limiter, scope string, rule ratelimit.Rule) fiber.Handler {
	return func(c fiber.Ctx) error {
		var body struct {
			Email string `json:"email"`
		}
		_ = json.Unmarshal(c.Body(), &body)
		key := scope + ":email:" + service.NormalizeEmail(body.Email)

		d, err := limiter.Allow(c.Context(), key, rule)
		if err != nil {
			log.Printf("ratelimit: %s: Redis error, fail-open: %v", scope, err)
			return c.Next()
		}
		if !d.Allowed {
			return tooManyRequests(c, d.RetryAfter)
		}

		if err := c.Next(); err != nil {
			return err
		}

		// Login sukses: kembalikan token yang tadi diambil supaya tidak mengurangi jatah.
		if c.Response().StatusCode() < 400 {
			limiter.Refund(c.Context(), key, rule)
		}
		return nil
	}
}

// tooManyRequests membalas 429 dengan header Retry-After (RFC 6585) kalau retryAfter diketahui.
func tooManyRequests(c fiber.Ctx, retryAfter time.Duration) error {
	if retryAfter > 0 {
		// Retry-After dalam detik, dibulatkan ke atas supaya klien tidak mencoba terlalu dini.
		secs := int(retryAfter.Seconds())
		if secs < 1 {
			secs = 1
		}
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(secs))
	}
	return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
		"status":  "error",
		"code":    "rate_limited",
		"message": "Terlalu banyak percobaan, coba lagi beberapa saat lagi",
	})
}
