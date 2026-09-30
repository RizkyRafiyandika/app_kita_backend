package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type DeviceHandler struct {
	service service.DeviceService
}

func NewDeviceHandler(s service.DeviceService) *DeviceHandler {
	return &DeviceHandler{service: s}
}

// Register dipanggil klien setelah login, saat app dibuka, dan setiap onNewToken dari FCM.
// Idempoten: device yang diperbarui selalu device milik sesi yang sedang login.
func (h *DeviceHandler) Register(c fiber.Ctx) error {
	var req model.RegisterDeviceRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  "error",
			"message": "Payload body tidak valid",
		})
	}

	p := middleware.CurrentUser(c)
	data, err := h.service.Register(c.Context(), p.UserID, p.DeviceID, &req)
	if err != nil {
		status := fiber.StatusInternalServerError
		if errors.Is(err, service.ErrValidation) {
			status = fiber.StatusBadRequest
		}
		return c.Status(status).JSON(fiber.Map{
			"status":  "error",
			"message": err.Error(),
		})
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Device berhasil didaftarkan",
		"data":    data,
	})
}
