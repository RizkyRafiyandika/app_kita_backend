package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"

	"github.com/gofiber/fiber/v3"
)

// EmailHandler: verifikasi email & lupa password lewat kode OTP (auth.md §1.13).
type EmailHandler struct {
	service service.EmailService
}

func NewEmailHandler(s service.EmailService) *EmailHandler {
	return &EmailHandler{service: s}
}

// RequestVerification: POST /auth/email/verify/request. Kirim kode ke email akun ini.
func (h *EmailHandler) RequestVerification(c fiber.Ctx) error {
	if err := h.service.RequestVerification(c.Context(), middleware.CurrentUser(c)); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Kode verifikasi dikirim ke email kamu",
	})
}

// ConfirmVerification: POST /auth/email/verify/confirm {"code"}.
func (h *EmailHandler) ConfirmVerification(c fiber.Ctx) error {
	var req model.ConfirmEmailRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	if err := h.service.ConfirmVerification(c.Context(), middleware.CurrentUser(c), req.Code); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Email terverifikasi",
	})
}

// ForgotPassword: POST /auth/password/forgot {"email"}. Jawabannya sama, terdaftar atau tidak.
func (h *EmailHandler) ForgotPassword(c fiber.Ctx) error {
	var req model.ForgotPasswordRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	if err := h.service.ForgotPassword(c.Context(), req.Email); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Kalau email itu terdaftar dan sudah diverifikasi, kode reset sudah dikirim",
	})
}

// ResetPassword: POST /auth/password/reset {"email","code","new_password"}.
func (h *EmailHandler) ResetPassword(c fiber.Ctx) error {
	var req model.ResetPasswordRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	if err := h.service.ResetPassword(c.Context(), &req); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Password diganti. Silakan masuk dengan password baru.",
	})
}

// RequestTransferCode: POST /devices/transfer/:id/email-code. HP baru, saat HP lama tidak ada.
func (h *EmailHandler) RequestTransferCode(c fiber.Ctx) error {
	if err := h.service.RequestTransferCode(c.Context(), middleware.CurrentUser(c), c.Params("id")); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Kode dikirim ke email akun",
	})
}

// ConfirmTransferCode: POST /devices/transfer/:id/email-confirm {"code"}. Berhasil = transfer
// completed, bentuk respons sama dengan endpoint pindah HP lainnya.
func (h *EmailHandler) ConfirmTransferCode(c fiber.Ctx) error {
	var req model.ConfirmEmailRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	view, err := h.service.ConfirmTransferCode(c.Context(), middleware.CurrentUser(c), c.Params("id"), req.Code)
	if err != nil {
		return authError(c, err)
	}
	return transferResponse(c, fiber.StatusOK, view)
}
