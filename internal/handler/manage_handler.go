package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"errors"

	"github.com/gofiber/fiber/v3"
)

type ManageHandler struct {
	manage service.ManageService
	links  service.FamilyLinkService
}

func NewManageHandler(m service.ManageService, l service.FamilyLinkService) *ManageHandler {
	return &ManageHandler{manage: m, links: l}
}

// SetPin: Patient mengaktifkan/mengganti PIN step-up.
func (h *ManageHandler) SetPin(c fiber.Ctx) error {
	var req model.SetManagePinRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.manage.SetPin(c.Context(), p.UserID, req.Pin); err != nil {
		return manageError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "message": "PIN disetel"})
}

// UpgradeLink: Patient menaikkan satu relasi aktif menjadi Penanggung Jawab (MANAGE_LIMITED).
func (h *ManageHandler) UpgradeLink(c fiber.Ctx) error {
	var req model.LinkActionRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.links.UpgradeToManage(c.Context(), p.UserID, req.LinkID); err != nil {
		return linkError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "message": "Relasi dijadikan Penanggung Jawab"})
}

// CreateProposal: Penanggung Jawab mengajukan perubahan + PIN.
func (h *ManageHandler) CreateProposal(c fiber.Ctx) error {
	var req model.CreateProposalRequest
	if err := c.Bind().Body(&req); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	proposal, err := h.manage.CreateProposal(c.Context(), p.UserID, req)
	if err != nil {
		return manageError(c, err)
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"status": "success",
		"data":   fiber.Map{"proposal_id": proposal.ID, "status": proposal.Status, "expires_at": proposal.ExpiresAt},
	})
}

// ListPending: Patient melihat proposal menunggu konfirmasi.
func (h *ManageHandler) ListPending(c fiber.Ctx) error {
	p := middleware.CurrentUser(c)
	rows, err := h.manage.ListPending(c.Context(), p.UserID)
	if err != nil {
		return manageError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "data": rows})
}

// Resolve: Patient menerima/menolak proposal. body { "decision": "applied" | "rejected" }.
func (h *ManageHandler) Resolve(c fiber.Ctx) error {
	id := c.Params("id")
	var body struct {
		Decision string `json:"decision"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return badBody(c)
	}
	p := middleware.CurrentUser(c)
	if err := h.manage.Resolve(c.Context(), p.UserID, id, body.Decision); err != nil {
		return manageError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success", "message": "Keputusan tersimpan"})
}

func manageError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, service.ErrValidation):
		return jsonErr(c, fiber.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, service.ErrPinRateLimited):
		return jsonErr(c, fiber.StatusTooManyRequests, "pin_rate_limited", err.Error())
	case errors.Is(err, service.ErrPinWrong):
		return jsonErr(c, fiber.StatusUnauthorized, "pin_wrong", err.Error())
	case errors.Is(err, service.ErrPinNotSet):
		return jsonErr(c, fiber.StatusConflict, "pin_not_set", err.Error())
	case errors.Is(err, service.ErrNotManageLink):
		return jsonErr(c, fiber.StatusForbidden, "not_manage_link", err.Error())
	case errors.Is(err, service.ErrProposalForbid):
		return jsonErr(c, fiber.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, service.ErrProposalInvalid):
		return jsonErr(c, fiber.StatusNotFound, "proposal_not_found", err.Error())
	case errors.Is(err, service.ErrProposalState):
		return jsonErr(c, fiber.StatusConflict, "proposal_state", err.Error())
	case errors.Is(err, service.ErrProposalIDTaken):
		return jsonErr(c, fiber.StatusConflict, "proposal_id_taken", err.Error())
	}
	return internalError(c, "manage", err)
}
