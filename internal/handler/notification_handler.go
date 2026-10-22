package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/service"
	"errors"
	"log/slog"

	"github.com/gofiber/fiber/v3"
)

type NotificationHandler struct {
	service service.NotificationService
}

func NewNotificationHandler(s service.NotificationService) *NotificationHandler {
	return &NotificationHandler{service: s}
}

type SendNotificationRequest struct {
	TargetToken string `json:"target_token"`
	Title       string `json:"title"`
	Body        string `json:"body"`
}

// SendNotification mengirim ke token mentah. Untuk uji coba dari Postman.
func (h *NotificationHandler) SendNotification(c fiber.Ctx) error {
	var req SendNotificationRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}

	msg := notifier.Message{Title: req.Title, Body: req.Body}
	if err := h.service.SendToToken(c.Context(), req.TargetToken, msg); err != nil {
		return notificationError(c, err)
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Notifikasi berhasil dikirim",
	})
}

// SendToDevice mengirim ke token yang tersimpan untuk device :id milik user yang login.
func (h *NotificationHandler) SendToDevice(c fiber.Ctx) error {
	var req model.SendDeviceNotificationRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}

	msg := notifier.Message{Title: req.Title, Body: req.Body}
	if err := h.service.SendToDevice(c.Context(), middleware.CurrentUser(c).UserID, c.Params("id"), msg); err != nil {
		return notificationError(c, err)
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Notifikasi berhasil dikirim",
	})
}

func notificationError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, service.ErrValidation):
		return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, notifier.ErrInvalidArgument):
		return jsonErr(c, fiber.StatusBadRequest, "fcm_invalid_argument", err.Error())
	case errors.Is(err, service.ErrDeviceNotFound):
		return jsonErr(c, fiber.StatusNotFound, "device_not_found", err.Error())
	case errors.Is(err, service.ErrDeviceNoToken):
		return jsonErr(c, fiber.StatusUnprocessableEntity, "device_no_token", err.Error())
	case errors.Is(err, notifier.ErrTokenGone):
		return jsonErr(c, fiber.StatusGone, "token_gone",
			"Token FCM sudah tidak berlaku dan sudah dihapus. Device perlu registrasi ulang.")
	}
	// Default: FCM gagal di sisi upstream.
	slog.Warn("kirim notifikasi uji gagal", "request_id", middleware.GetRequestID(c), "err", err)
	return jsonErr(c, fiber.StatusBadGateway, "fcm_error", "Gagal mengirim notifikasi lewat FCM")
}
