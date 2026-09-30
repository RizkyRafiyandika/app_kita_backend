package middleware

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

const HeaderXDeviceID = "X-Device-ID"

type deviceKey struct{}

func RequireDeviceID() fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := uuid.Parse(strings.TrimSpace(c.Get(HeaderXDeviceID)))
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status":  "error",
				"code":    "validation_error",
				"message": "Header " + HeaderXDeviceID + " wajib berisi UUID",
			})
		}

		fiber.Locals(c, deviceKey{}, id.String())
		return c.Next()
	}
}

func DeviceID(c fiber.Ctx) string {
	return fiber.Locals[string](c, deviceKey{})
}
