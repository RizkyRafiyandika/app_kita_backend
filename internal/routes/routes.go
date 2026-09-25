package routes

import (
	"app-kita/internal/handler"
	"app-kita/internal/repository"
	"app-kita/internal/service"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func SetupRoutes(app *fiber.App, db *gorm.DB) {
	// Health check endpoint
	app.Get("/health", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"status":  "ok",
			"message": "App-Kita Backend is running",
		})
	})

	// Dependency Injection template/boilerplate
	repo := repository.NewTemplateRepository(db)
	svc := service.NewTemplateService(repo)
	h := handler.NewTemplateHandler(svc)

	// API Versioning Group
	api := app.Group("/api/v1")

	// Endpoint template (bisa diganti sesuai modul Anda nantinya)
	templates := api.Group("/templates")
	templates.Get("/", h.GetAll)
	templates.Get("/:id", h.GetByID)
	templates.Post("/", h.Create)
	templates.Put("/:id", h.Update)
	templates.Delete("/:id", h.Delete)
}
