package routes

import (
	"app-kita/internal/authn"
	"app-kita/internal/config"
	"app-kita/internal/handler"
	"app-kita/internal/middleware"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func SetupRoutes(app *fiber.App, db *gorm.DB, notif notifier.Notifier, jwtCfg config.JWTConfig) {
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

	api := app.Group("/api/v1", middleware.RequireDeviceID())

	// Endpoint template (bisa diganti sesuai modul Anda nantinya)
	templates := api.Group("/templates")
	templates.Get("/", h.GetAll)
	templates.Get("/:id", h.GetByID)
	templates.Post("/", h.Create)
	templates.Put("/:id", h.Update)
	templates.Delete("/:id", h.Delete)

	signer := authn.NewSigner(jwtCfg.Key, authn.Options{Issuer: jwtCfg.Issuer, Audience: jwtCfg.Audience})
	authSvc := service.NewAuthService(repository.NewAuthRepository(db), signer, service.AuthConfig{})
	authHandler := handler.NewAuthHandler(authSvc, signer.JWKS())
	requireAuth := middleware.RequireAuth(signer.Verifier())
	requireActiveSession := middleware.RequireActiveSession(authSvc)

	// Public key untuk service lain yang ingin memverifikasi access token sendiri.
	app.Get("/.well-known/jwks.json", authHandler.JWKS)

	// Fiber menjalankan handler sesuai urutan argumen: middleware harus di depan handler.
	auth := api.Group("/auth")
	auth.Post("/register", middleware.LimitByIP(10, 10*time.Minute), authHandler.Register)
	auth.Post("/login",
		middleware.LimitByIP(30, time.Minute),
		middleware.LimitFailedLoginByEmail(5, 15*time.Minute),
		authHandler.Login,
	)
	auth.Post("/refresh", authHandler.Refresh)
	auth.Post("/logout", requireAuth, authHandler.Logout)
	auth.Post("/logout-all", requireAuth, requireActiveSession, authHandler.LogoutAll)
	api.Get("/me", requireAuth, authHandler.Me)

	// Device + notifikasi FCM (butuh login)
	deviceRepo := repository.NewDeviceRepository(db)
	deviceHandler := handler.NewDeviceHandler(service.NewDeviceService(deviceRepo))
	notifHandler := handler.NewNotificationHandler(service.NewNotificationService(notif, deviceRepo))

	devices := api.Group("/devices", requireAuth, requireActiveSession)
	devices.Post("/", deviceHandler.Register)
	devices.Post("/:id/notifications", notifHandler.SendToDevice)

	// Kirim ke token mentah, untuk uji coba. Hapus sebelum production: user mana pun yang
	// login bisa memakai kredensial Firebase server untuk push ke token apa saja.
	app.Post("/api/send-notification", requireAuth, requireActiveSession, notifHandler.SendNotification)
}
