package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"context"
	"errors"
	"strconv"

	"github.com/gofiber/fiber/v3"
)

type FamilyLinkHandler struct {
	service  service.FamilyLinkService
	observed service.ObservedService
}

func NewFamilyLinkHandler(s service.FamilyLinkService, o service.ObservedService) *FamilyLinkHandler {
	return &FamilyLinkHandler{service: s, observed: o}
}

func (h *FamilyLinkHandler) Invite(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	resp, err := h.service.Invite(c.Context(), p.UserID)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{"status": "success", "data": resp})
}

func (h *FamilyLinkHandler) Claim(c fiber.Ctx) error {
	var req model.ClaimRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	result, err := h.service.Claim(c.Context(), p.UserID, req.Code)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "success",
		"message": "Kode diterima, menunggu persetujuan pemilik akun",
		"data":    result,
	})
}

func (h *FamilyLinkHandler) Approve(c fiber.Ctx) error {
	return h.patientAction(c, h.service.Approve, "Relasi disetujui")
}

func (h *FamilyLinkHandler) Reject(c fiber.Ctx) error {
	return h.patientAction(c, h.service.Reject, "Relasi ditolak")
}

func (h *FamilyLinkHandler) Revoke(c fiber.Ctx) error {
	return h.patientAction(c, h.service.Revoke, "Akses dicabut")
}

// Leave: Observer berhenti memantau relasi aktif atau membatalkan permintaan yang masih pending.
func (h *FamilyLinkHandler) Leave(c fiber.Ctx) error {
	var req model.LinkActionRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.service.Leave(c.Context(), p.UserID, req.LinkID); err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "message": "Berhenti memantau"})
}

func (h *FamilyLinkHandler) patientAction(c fiber.Ctx, fn func(ctx context.Context, patientID, linkID string) error, msg string) error {
	var req model.LinkActionRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := fn(c.Context(), p.UserID, req.LinkID); err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "message": msg})
}

// SetLevel: Patient mengubah level izin relasi aktif. body { "link_id": "...", "level": "VIEW_FULL" }.
func (h *FamilyLinkHandler) SetLevel(c fiber.Ctx) error {
	var req model.SetLevelRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.service.SetLevel(c.Context(), p.UserID, req.LinkID, req.Level); err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "message": "Level izin diperbarui"})
}

func (h *FamilyLinkHandler) ListObservers(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	views, err := h.service.ListObservers(c.Context(), p.UserID)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": views})
}

// ListObserved: GET /observed -- orang yang dipantau user ini (claimed + active).
func (h *FamilyLinkHandler) ListObserved(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	views, err := h.observed.List(c.Context(), p.UserID)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": views})
}

// ObservedToday: GET /observed/:patient_id/today?date=YYYY-MM-DD (date opsional).
func (h *FamilyLinkHandler) ObservedToday(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	ctx := service.WithCallerDeviceID(c.Context(), p.DeviceID)
	data, err := h.observed.Today(ctx, p.UserID, c.Params("patient_id"), c.Query("date"))
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": data})
}

// ObservedHistory: GET /observed/:patient_id/history?days=N. Batas hari mengikuti level (§12.3).
func (h *FamilyLinkHandler) ObservedHistory(c fiber.Ctx) error {
	days, _ := strconv.Atoi(c.Query("days"))
	p := middleware.CurrentUser(c)
	data, err := h.observed.History(c.Context(), p.UserID, c.Params("patient_id"), days)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": data})
}

// SetObservedOfflineMute: POST /observed/:patient_id/offline-mute -- body { "muted": true|false }.
func (h *FamilyLinkHandler) SetObservedOfflineMute(c fiber.Ctx) error {
	var req struct {
		Muted bool `json:"muted"`
	}
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	muted, err := h.observed.SetOfflineMute(c.Context(), p.UserID, c.Params("patient_id"), req.Muted)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   fiber.Map{"muted_while_offline": muted},
	})
}

// FamilyOverview: GET /family/overview -- ringkasan keluarga & status harian semua anggota aktif
// dalam 1 request untuk Beranda & tab Keluarga.
func (h *FamilyLinkHandler) FamilyOverview(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	ctx := service.WithCallerDeviceID(c.Context(), p.DeviceID)
	data, err := h.observed.Overview(ctx, p.UserID)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": data})
}

// MarkAlertsReadAll: POST /alerts/read-all -- simpan waktu baca lonceng notifikasi di server.
func (h *FamilyLinkHandler) MarkAlertsReadAll(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	readAt, err := h.observed.MarkAlertsRead(c.Context(), p.UserID)
	if err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   fiber.Map{"alerts_read_at": readAt},
	})
}

func linkError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, service.ErrValidation):
		return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, service.ErrInviteInvalid), errors.Is(err, service.ErrInviteExpired):
		return jsonErr(c, fiber.StatusBadRequest, "invite_invalid", err.Error())
	case errors.Is(err, service.ErrSelfLink):
		return jsonErr(c, fiber.StatusBadRequest, "self_link", err.Error())
	case errors.Is(err, service.ErrLinkWrongState), errors.Is(err, service.ErrAlreadyMonitored):
		return jsonErr(c, fiber.StatusConflict, "link_conflict", err.Error())
	case errors.Is(err, service.ErrLinkNotFound):
		return jsonErr(c, fiber.StatusNotFound, "link_not_found", err.Error())
	case errors.Is(err, service.ErrLinkForbidden):
		return jsonErr(c, fiber.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, service.ErrPinNotSet):
		return jsonErr(c, fiber.StatusConflict, "pin_not_set", err.Error())
	}
	return internalError(c, "link", err)
}
