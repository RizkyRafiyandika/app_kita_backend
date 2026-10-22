package handler

import (
	"app-kita/internal/middleware"
	"log/slog"

	"github.com/gofiber/fiber/v3"
)

// Bentuk error seragam di semua endpoint: {"status":"error","code":"...","message":"..."}.

func jsonErr(c fiber.Ctx, status int, code, msg string) error {
	return c.Status(status).JSON(fiber.Map{"status": "error", "code": code, "message": msg})
}

func badBody(c fiber.Ctx) error {
	return jsonErr(c, fiber.StatusBadRequest, "invalid_body", "Payload body tidak valid")
}

// internalError mencatat error tak terduga (DB mati, constraint, dll.) beserta request_id, lalu
// membalas 500 generik. Detail error tidak pernah dikirim ke klien.
func internalError(c fiber.Ctx, scope string, err error) error {
	slog.Error("handler gagal",
		"scope", scope,
		"request_id", middleware.GetRequestID(c),
		"path", c.Path(),
		"err", err,
	)
	return jsonErr(c, fiber.StatusInternalServerError, "internal_error", "Terjadi kesalahan di server")
}
