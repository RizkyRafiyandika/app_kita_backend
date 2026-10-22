package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
)

type CanaryHandler struct {
	service service.CanaryService
}

func NewCanaryHandler(s service.CanaryService) *CanaryHandler {
	return &CanaryHandler{service: s}
}

// Ingest: POST /api/v1/canary. user dari token.
func (h *CanaryHandler) Ingest(c fiber.Ctx) error {
	var req model.CanaryPingRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.service.Ingest(c.Context(), p.UserID, req); err != nil {
		if errors.Is(err, service.ErrValidation) {
			return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
		}
		return internalError(c, "canary", err)
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"status": "success"})
}

// Reliability: GET /api/v1/admin/reliability?days=7. Agregat keandalan kenari per merek.
func (h *CanaryHandler) Reliability(c fiber.Ctx) error {
	days := 7
	if d, err := strconv.Atoi(c.Query("days", "7")); err == nil && d > 0 && d <= 365 {
		days = d
	}
	since := time.Now().UTC().AddDate(0, 0, -days)
	buckets, err := h.service.Reliability(c.Context(), since)
	if err != nil {
		return internalError(c, "reliability", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": buckets})
}
