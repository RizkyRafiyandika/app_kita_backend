package handler

import (
	"app-kita/internal/authn"
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"
	"log"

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
		return invalidBody(c)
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
		return invalidBody(c)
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
		return invalidBody(c)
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

func (h *AuthHandler) JWKS(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "public, max-age=300")
	return c.JSON(h.jwks)
}

// di cache proxy atau HTTP client.
func tokenResponse(c fiber.Ctx, status int, message string, data any) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(status).JSON(fiber.Map{
		"status":  "success",
		"message": message,
		"data":    data,
	})
}

func invalidBody(c fiber.Ctx) error {
	return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
		"status":  "error",
		"code":    "invalid_body",
		"message": "Payload body tidak valid",
	})
}

func authError(c fiber.Ctx, err error) error {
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
	case errors.Is(err, service.ErrInvalidCredentials):
		return middleware.Unauthorized(c, "invalid_credentials", err.Error())
	case errors.Is(err, service.ErrTokenReused):
		return middleware.Unauthorized(c, "token_reused", err.Error())
	case errors.Is(err, authn.ErrTokenExpired):
		return middleware.Unauthorized(c, "token_expired", err.Error())
	case errors.Is(err, authn.ErrTokenInvalid):
		return middleware.Unauthorized(c, "token_invalid", err.Error())
	}

	// Error tak terduga (DB mati, dll.): detailnya ke log, bukan ke klien.
	log.Printf("auth: %v", err)
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
		"status":  "error",
		"code":    "internal_error",
		"message": "Terjadi kesalahan di server",
	})
}
