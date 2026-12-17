package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type FamilyE2EEHandler struct {
	service service.FamilyE2EEService
}

func NewFamilyE2EEHandler(s service.FamilyE2EEService) *FamilyE2EEHandler {
	return &FamilyE2EEHandler{service: s}
}

// RegisterDeviceKeys: POST /api/v1/devices/keys
func (h *FamilyE2EEHandler) RegisterDeviceKeys(c fiber.Ctx) error {
	var req model.RegisterDeviceKeysRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.service.RegisterDeviceKeys(c.Context(), p.UserID, p.DeviceID, req); err != nil {
		switch {
		case errors.Is(err, service.ErrValidation):
			return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
		case errors.Is(err, service.ErrDeviceNotRegistered):
			return jsonErr(c, fiber.StatusNotFound, "device_not_found", err.Error())
		default:
			return internalError(c, "device_keys", err)
		}
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Kunci publik perangkat disimpan",
	})
}

// ListKeyTargets: GET /api/v1/links/key-targets
func (h *FamilyE2EEHandler) ListKeyTargets(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	targets, err := h.service.ListKeyTargets(c.Context(), p.UserID)
	if err != nil {
		return internalError(c, "key_targets", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   targets,
	})
}

// UploadLinkKey: POST /api/v1/links/:id/keys
func (h *FamilyE2EEHandler) UploadLinkKey(c fiber.Ctx) error {
	var req model.UploadLinkKeyRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.service.UploadLinkKey(c.Context(), p.UserID, p.DeviceID, c.Params("id"), req); err != nil {
		switch {
		case errors.Is(err, service.ErrDeviceNotRegistered):
			return jsonErr(c, fiber.StatusNotFound, "device_not_found", err.Error())
		case errors.Is(err, service.ErrKeyLevelForbidden):
			return jsonErr(c, fiber.StatusForbidden, "key_level_forbidden", err.Error())
		default:
			return linkError(c, err)
		}
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Kunci enkripsi keluarga disimpan",
	})
}
