package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type SyncHandler struct {
	service service.SyncService
}

func NewSyncHandler(s service.SyncService) *SyncHandler {
	return &SyncHandler{service: s}
}

func (h *SyncHandler) Sync(c fiber.Ctx) error {
	var req model.SyncRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  "error",
			"message": "Payload body tidak valid",
		})
	}

	p := middleware.CurrentUser(c)
	resp, err := h.service.Sync(c.Context(), p.UserID, p.DeviceID, req)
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
		"status": "success",
		"data":   resp,
	})
}
