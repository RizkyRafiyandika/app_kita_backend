package handler

import (
	"app-kita/internal/service"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

type AdminHandler struct {
	metrics service.MetricsService
}

func NewAdminHandler(m service.MetricsService) *AdminHandler {
	return &AdminHandler{metrics: m}
}

// Metrics: GET /api/v1/admin/metrics?days=7. Metrik produk Fase 2 (§17).
func (h *AdminHandler) Metrics(c fiber.Ctx) error {
	days := 7
	if d, err := strconv.Atoi(c.Query("days", "7")); err == nil && d > 0 && d <= 365 {
		days = d
	}
	data, err := h.metrics.Product(c.Context(), days)
	if err != nil {
		return internalError(c, "metrics", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": data})
}
