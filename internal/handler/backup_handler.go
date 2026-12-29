package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type BackupHandler struct {
	service service.BackupService
}

func NewBackupHandler(s service.BackupService) *BackupHandler {
	return &BackupHandler{service: s}
}

// PutVault: PUT /api/v1/backup/vault
func (h *BackupHandler) PutVault(c fiber.Ctx) error {
	var req model.PutBackupVaultRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	meta, err := h.service.PutVault(c.Context(), p.UserID, p.DeviceID, req)
	if err != nil {
		return h.handleErr(c, "backup_put_vault", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   meta,
	})
}

// GetMeta: GET /api/v1/backup/vault/meta
func (h *BackupHandler) GetMeta(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	meta, err := h.service.GetMeta(c.Context(), p.UserID)
	if err != nil {
		return internalError(c, "backup_meta", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   meta,
	})
}

// DownloadVault: GET /api/v1/backup/vault
func (h *BackupHandler) DownloadVault(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	vault, err := h.service.DownloadVault(c.Context(), p.UserID)
	if err != nil {
		return h.handleErr(c, "backup_download", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   vault,
	})
}

// DeleteVault: DELETE /api/v1/backup/vault
func (h *BackupHandler) DeleteVault(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	if err := h.service.DeleteVault(c.Context(), p.UserID); err != nil {
		return internalError(c, "backup_delete", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Cadangan terenkripsi dihapus",
	})
}

// UploadGuardianKey: POST /api/v1/backup/guardians
func (h *BackupHandler) UploadGuardianKey(c fiber.Ctx) error {
	var req model.UploadGuardianKeyRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.service.UploadGuardianKey(c.Context(), p.UserID, p.DeviceID, req); err != nil {
		return h.handleErr(c, "backup_guardian_key", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Kunci pemulihan keluarga disimpan",
	})
}

// CreateRecoveryRequest: POST /api/v1/backup/recovery/requests
func (h *BackupHandler) CreateRecoveryRequest(c fiber.Ctx) error {
	var req model.CreateRecoveryRequestBody
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	view, err := h.service.CreateRecoveryRequest(c.Context(), p.UserID, p.DeviceID, req.LinkID)
	if err != nil {
		return h.handleErr(c, "backup_recovery_create", err)
	}
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"status": "success",
		"data":   view,
	})
}

// ListIncomingRecoveryRequests: GET /api/v1/backup/recovery/requests/incoming
func (h *BackupHandler) ListIncomingRecoveryRequests(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	rows, err := h.service.ListIncomingRecoveryRequests(c.Context(), p.UserID, p.DeviceID)
	if err != nil {
		return internalError(c, "backup_recovery_incoming", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   rows,
	})
}

// ApproveRecoveryRequest: POST /api/v1/backup/recovery/requests/:id/approve
func (h *BackupHandler) ApproveRecoveryRequest(c fiber.Ctx) error {
	var req model.ApproveRecoveryRequestBody
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.service.ApproveRecoveryRequest(c.Context(), p.UserID, p.DeviceID, c.Params("id"), req); err != nil {
		return h.handleErr(c, "backup_recovery_approve", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Pemulihan cadangan disetujui",
	})
}

// RejectRecoveryRequest: POST /api/v1/backup/recovery/requests/:id/reject
func (h *BackupHandler) RejectRecoveryRequest(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	if err := h.service.RejectRecoveryRequest(c.Context(), p.UserID, c.Params("id")); err != nil {
		return h.handleErr(c, "backup_recovery_reject", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Permintaan pemulihan ditolak",
	})
}

// ListOutgoingRecoveryRequests: GET /api/v1/backup/recovery/requests/outgoing
func (h *BackupHandler) ListOutgoingRecoveryRequests(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	rows, err := h.service.ListOutgoingRecoveryRequests(c.Context(), p.UserID, p.DeviceID)
	if err != nil {
		return internalError(c, "backup_recovery_outgoing", err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   rows,
	})
}

func (h *BackupHandler) handleErr(c fiber.Ctx, op string, err error) error {
	switch {
	case errors.Is(err, service.ErrValidation):
		return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, service.ErrDeviceNotRegistered):
		return jsonErr(c, fiber.StatusNotFound, "device_not_found", err.Error())
	case errors.Is(err, service.ErrDeviceInactive):
		return jsonErr(c, fiber.StatusForbidden, "device_inactive", err.Error())
	case errors.Is(err, service.ErrBackupNotFound):
		return jsonErr(c, fiber.StatusNotFound, "backup_not_found", err.Error())
	case errors.Is(err, service.ErrGuardianNotReady):
		return jsonErr(c, fiber.StatusConflict, "guardian_not_ready", err.Error())
	case errors.Is(err, service.ErrRecoveryNotFound):
		return jsonErr(c, fiber.StatusNotFound, "recovery_not_found", err.Error())
	case errors.Is(err, service.ErrRecoveryAlreadyClosed):
		return jsonErr(c, fiber.StatusConflict, "recovery_already_closed", err.Error())
	case errors.Is(err, service.ErrKeyLevelForbidden):
		return jsonErr(c, fiber.StatusForbidden, "key_level_forbidden", err.Error())
	case errors.Is(err, service.ErrLinkNotFound), errors.Is(err, service.ErrLinkWrongState):
		return linkError(c, err)
	default:
		return internalError(c, op, err)
	}
}
