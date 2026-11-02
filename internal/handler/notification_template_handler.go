package handler

import (
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type NotificationTemplateHandler struct {
	service service.NotificationTemplateService
}

func NewNotificationTemplateHandler(s service.NotificationTemplateService) *NotificationTemplateHandler {
	return &NotificationTemplateHandler{service: s}
}

func (h *NotificationTemplateHandler) List(c fiber.Ctx) error {
	items, err := h.service.List(c.Context(), c.Query("channel"))
	if errors.Is(err, service.ErrValidation) {
		return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
	}
	if err != nil {
		return internalError(c, "notification_templates", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": items})
}
