package handler

import (
	"app-kita/internal/middleware"
	"app-kita/internal/model"
	"app-kita/internal/service"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/gofiber/fiber/v3"
)

type transferRequestBody struct {
	PublicKey string `json:"public_key"`
}

type transferApproveBody struct {
	Package string `json:"package"`
}

type DeviceTransferHandler struct {
	service service.DeviceTransferService
}

func NewDeviceTransferHandler(s service.DeviceTransferService) *DeviceTransferHandler {
	return &DeviceTransferHandler{service: s}
}

func (h *DeviceTransferHandler) Request(c fiber.Ctx) error {
	var body transferRequestBody
	if err := optionalJSON(c, &body); err != nil {
		return authError(c, err)
	}
	view, created, err := h.service.Request(c.Context(), middleware.CurrentUser(c), body.PublicKey)
	if err != nil {
		return authError(c, err)
	}
	status := fiber.StatusOK
	if created {
		status = fiber.StatusCreated
	}
	return transferResponse(c, status, view)
}

func (h *DeviceTransferHandler) Get(c fiber.Ctx) error {
	view, err := h.service.Get(c.Context(), middleware.CurrentUser(c), c.Params("id"))
	if err != nil {
		return authError(c, err)
	}
	return transferResponse(c, fiber.StatusOK, view)
}

func (h *DeviceTransferHandler) Incoming(c fiber.Ctx) error {
	view, err := h.service.Incoming(c.Context(), middleware.CurrentUser(c))
	if err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   model.IncomingTransferResponse{Transfer: view},
	})
}

func (h *DeviceTransferHandler) Approve(c fiber.Ctx) error {
	var body transferApproveBody
	if err := optionalJSON(c, &body); err != nil {
		return authError(c, err)
	}
	view, err := h.service.Approve(c.Context(), middleware.CurrentUser(c), c.Params("id"), body.Package)
	if err != nil {
		return authError(c, err)
	}
	return transferResponse(c, fiber.StatusOK, view)
}

func (h *DeviceTransferHandler) Reject(c fiber.Ctx) error {
	view, err := h.service.Reject(c.Context(), middleware.CurrentUser(c), c.Params("id"))
	if err != nil {
		return authError(c, err)
	}
	return transferResponse(c, fiber.StatusOK, view)
}

func (h *DeviceTransferHandler) Cancel(c fiber.Ctx) error {
	view, err := h.service.Cancel(c.Context(), middleware.CurrentUser(c), c.Params("id"))
	if err != nil {
		return authError(c, err)
	}
	return transferResponse(c, fiber.StatusOK, view)
}

func (h *DeviceTransferHandler) Package(c fiber.Ctx) error {
	payload, err := h.service.Package(c.Context(), middleware.CurrentUser(c), c.Params("id"))
	if err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data":   model.TransferPackageResponse{Package: base64.StdEncoding.EncodeToString(payload)},
	})
}

func (h *DeviceTransferHandler) AckPackage(c fiber.Ctx) error {
	if err := h.service.AckPackage(c.Context(), middleware.CurrentUser(c), c.Params("id")); err != nil {
		return authError(c, err)
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "success"})
}

func optionalJSON(c fiber.Ctx, out any) error {
	raw := bytes.TrimSpace(c.Body())
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: body harus JSON", service.ErrValidation)
	}
	return nil
}

func transferResponse(c fiber.Ctx, status int, view *model.TransferView) error {
	return c.Status(status).JSON(fiber.Map{
		"status": "success",
		"data":   fiber.Map{"transfer": view},
	})
}
