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
		return badBody(c)
	}

	p := middleware.CurrentUser(c)
	resp, err := h.service.Sync(c.Context(), p.UserID, p.DeviceID, req)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrValidation):
			return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
		case errors.Is(err, service.ErrDeviceInactive):
			return jsonErr(c, fiber.StatusConflict, "device_inactive", err.Error())
		}
		return internalError(c, "sync", err)
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   resp,
	})
}
