package middleware

import (
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

const HeaderXRequestID = "X-Request-ID"

type requestIDKey struct{}

func RequestID() fiber.Handler {
	return func(c fiber.Ctx) error {
		id := c.Get(HeaderXRequestID)
		if id == "" || len(id) > 64 {
			id = uuid.NewString()
		}
		fiber.Locals(c, requestIDKey{}, id)
		c.Set(HeaderXRequestID, id)
		return c.Next()
	}
}

func GetRequestID(c fiber.Ctx) string {
	return fiber.Locals[string](c, requestIDKey{})
}

func AccessLog() fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		slog.Info("http",
			"request_id", GetRequestID(c),
			"method", c.Method(),
			"path", c.Path(),
			"status", c.Response().StatusCode(),
			"dur_ms", time.Since(start).Milliseconds(),
		)
		return err
	}
}

func Recover() fiber.Handler {
	return func(c fiber.Ctx) (err error) {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic dipulihkan",
					"request_id", GetRequestID(c),
					"path", c.Path(),
					"panic", r,
				)
				err = c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
					"status":  "error",
					"code":    "internal_error",
					"message": "Terjadi kesalahan di server",
				})
			}
		}()
		return c.Next()
	}
}
