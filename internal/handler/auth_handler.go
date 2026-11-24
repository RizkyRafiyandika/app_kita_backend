package handler

import (
	"app-kita/internal/authn"
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type AuthHandler struct {
	service service.AuthService
	jwks    authn.JWKS
}

func NewAuthHandler(s service.AuthService, jwks authn.JWKS) *AuthHandler {
	return &AuthHandler{service: s, jwks: jwks}
}

func (h *AuthHandler) Register(c fiber.Ctx) error {
	var req model.RegisterRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}

	data, err := h.service.Register(c.Context(), middleware.DeviceID(c), &req)
	if err != nil {
		return authError(c, err)
	}
	return tokenResponse(c, fiber.StatusCreated, "Akun berhasil dibuat", data)
}

func (h *AuthHandler) Login(c fiber.Ctx) error {
	var req model.LoginRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}

	data, err := h.service.Login(c.Context(), middleware.DeviceID(c), &req)
	if err != nil {
		return authError(c, err)
	}
	return tokenResponse(c, fiber.StatusOK, "Login berhasil", data)
}

func (h *AuthHandler) Refresh(c fiber.Ctx) error {
	var req model.RefreshRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}

	data, err := h.service.Refresh(c.Context(), middleware.DeviceID(c), &req)
	if err != nil {
		return authError(c, err)
	}
	return tokenResponse(c, fiber.StatusOK, "Token diperbarui", data)
}

// Logout mencabut sesi ini dan melepas token FCM device-nya.
func (h *AuthHandler) Logout(c fiber.Ctx) error {
	if err := h.service.Logout(c.Context(), middleware.CurrentUser(c)); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Logout berhasil",
	})
}

// LogoutAll mencabut semua sesi user di semua device, termasuk sesi ini.
func (h *AuthHandler) LogoutAll(c fiber.Ctx) error {
	if err := h.service.LogoutAll(c.Context(), middleware.CurrentUser(c)); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Semua sesi berhasil dicabut",
	})
}

func (h *AuthHandler) Me(c fiber.Ctx) error {
	data, err := h.service.Me(c.Context(), middleware.CurrentUser(c))
	if err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   data,
	})
}

// ActivateDevice: POST /devices/activate. "Pindahkan pengingat ke HP ini" (§12.4).
func (h *AuthHandler) ActivateDevice(c fiber.Ctx) error {
	if err := h.service.ActivateDevice(c.Context(), middleware.CurrentUser(c)); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Pengingat dipindahkan ke HP ini",
	})
}

func (h *AuthHandler) ChangePassword(c fiber.Ctx) error {
	var req model.ChangePasswordRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	if err := h.service.ChangePassword(c.Context(), middleware.CurrentUser(c), &req); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Password diganti. HP lain yang masih masuk sudah dikeluarkan.",
	})
}

func (h *AuthHandler) JWKS(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "public, max-age=300")
	return c.JSON(h.jwks)
}

// tokenResponse memasang Cache-Control: no-store supaya token tidak tersimpan di cache proxy atau
// HTTP client (RFC 6749 §5.1).
func tokenResponse(c fiber.Ctx, status int, message string, data any) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(status).JSON(fiber.Map{
		"status":  "success",
		"message": message,
		"data":    data,
	})
}

func authError(c fiber.Ctx, err error) error {
	// Sesi dicabut dengan alasan (session_moved, session_password_changed, token_reused).
	if code, ok := authn.RevokedCode(err); ok {
		return middleware.Unauthorized(c, code, err.Error())
	}
	switch {
	case errors.Is(err, service.ErrValidation):
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  "error",
			"code":    "validation_error",
			"message": err.Error(),
		})
	case errors.Is(err, service.ErrEmailTaken):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  "error",
			"code":    "email_taken",
			"message": err.Error(),
		})
	case errors.Is(err, service.ErrUsernameTaken):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  "error",
			"code":    "username_taken",
			"message": err.Error(),
		})
	case errors.Is(err, service.ErrInvalidCredentials):
		return middleware.Unauthorized(c, "invalid_credentials", err.Error())
	case errors.Is(err, service.ErrPasswordWrong):
		// 403 seperti DELETE /me: 401 dicadangkan untuk masalah token supaya authenticator
		// klien tidak mencoba refresh.
		return jsonErr(c, fiber.StatusForbidden, "password_wrong", "Password salah")
	case errors.Is(err, service.ErrTransferRequired):
		return jsonErr(c, fiber.StatusConflict, "transfer_required", err.Error())
	case errors.Is(err, service.ErrAlreadyActive):
		return jsonErr(c, fiber.StatusConflict, "already_active", err.Error())
	case errors.Is(err, service.ErrTransferNotFound):
		return jsonErr(c, fiber.StatusNotFound, "transfer_not_found", err.Error())
	case errors.Is(err, service.ErrTransferNotPending):
		return jsonErr(c, fiber.StatusConflict, "transfer_not_pending", err.Error())
	case errors.Is(err, service.ErrPackageTooLarge):
		return jsonErr(c, fiber.StatusRequestEntityTooLarge, "package_too_large", err.Error())
	case errors.Is(err, service.ErrPackageNotFound):
		return jsonErr(c, fiber.StatusNotFound, "package_not_found", err.Error())
	case errors.Is(err, service.ErrInvalidOTP):
		return jsonErr(c, fiber.StatusBadRequest, "invalid_code", err.Error())
	case errors.Is(err, service.ErrOTPCooldown):
		return jsonErr(c, fiber.StatusTooManyRequests, "code_cooldown", err.Error())
	case errors.Is(err, service.ErrEmailAlreadyVerified):
		return jsonErr(c, fiber.StatusConflict, "email_already_verified", err.Error())
	case errors.Is(err, authn.ErrTokenExpired):
		return middleware.Unauthorized(c, "token_expired", err.Error())
	case errors.Is(err, authn.ErrTokenInvalid):
		return middleware.Unauthorized(c, "token_invalid", err.Error())
	}

	// Error tak terduga (DB mati, dll.): detailnya ke log, bukan ke klien.
	return internalError(c, "auth", err)
}
