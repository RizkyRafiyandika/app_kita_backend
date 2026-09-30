package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/service"
	"errors"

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
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  "error",
			"message": "Payload body tidak valid",
		})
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
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  "error",
			"message": "Payload body tidak valid",
		})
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
	status := fiber.StatusBadGateway // default: FCM gagal di sisi upstream
	message := err.Error()

	switch {
	case errors.Is(err, service.ErrValidation), errors.Is(err, notifier.ErrInvalidArgument):
		status = fiber.StatusBadRequest
	case errors.Is(err, service.ErrDeviceNotFound):
		status = fiber.StatusNotFound
	case errors.Is(err, service.ErrDeviceNoToken):
		status = fiber.StatusUnprocessableEntity
	case errors.Is(err, notifier.ErrTokenGone):
		status = fiber.StatusGone
		message = "Token FCM sudah tidak berlaku dan sudah dihapus. Device perlu registrasi ulang."
	}

	return c.Status(status).JSON(fiber.Map{
		"status":  "error",
		"message": message,
	})
}
