package handler

import (
	"app-kita/internal/authn"
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type AccountHandler struct {
	service service.AccountService
}

func NewAccountHandler(s service.AccountService) *AccountHandler {
	return &AccountHandler{service: s}
}

// Delete: DELETE /api/v1/me, body { "password": "..." }. Menghapus akun (§12.6).
func (h *AccountHandler) Delete(c fiber.Ctx) error {
	var req model.DeleteAccountRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	err := h.service.DeleteAccount(c.Context(), middleware.CurrentUser(c), req.Password)
	switch {
	case err == nil:
		return c.Status(fiber.StatusOK).JSON(fiber.Map{
			"status":  "success",
			"message": "Akun dihapus. Data akan dihapus permanen dalam 30 hari.",
		})
	case errors.Is(err, service.ErrValidation):
		return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, service.ErrInvalidCredentials):
		return jsonErr(c, fiber.StatusForbidden, "password_wrong", "Password salah")
	case errors.Is(err, authn.ErrTokenInvalid):
		return middleware.Unauthorized(c, "token_invalid", err.Error())
	}
	return internalError(c, "account", err)
}
