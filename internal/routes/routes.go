package routes

import (
	"app-kita/internal/authn"
	"app-kita/internal/config"
	"app-kita/internal/handler"
	"app-kita/internal/middleware"
	"app-kita/internal/notifier"
	"app-kita/internal/ratelimit"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func SetupRoutes(app *fiber.App, db *gorm.DB, notif notifier.Notifier, jwtCfg config.JWTConfig, limiter ratelimit.Limiter) {
	health := func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok", "message": "App-Kita Backend is running"})
	}
	app.Get("/health", health)
	app.Get("/healthz", health) // nama di PRD Lampiran A #1

	api := app.Group("/api/v1", middleware.RequireDeviceID())

	signer := authn.NewSigner(jwtCfg.Key, authn.Options{Issuer: jwtCfg.Issuer, Audience: jwtCfg.Audience})
	authSvc := service.NewAuthService(repository.NewAuthRepository(db), signer, service.AuthConfig{})
	authHandler := handler.NewAuthHandler(authSvc, signer.JWKS())
	requireAuth := middleware.RequireAuth(signer.Verifier())
	requireActiveSession := middleware.RequireActiveSession(authSvc)

	app.Get("/.well-known/jwks.json", authHandler.JWKS)

	registerRule := ratelimit.RuleFromWindow(5, 10*time.Minute)
	loginIPRule := ratelimit.RuleFromWindow(10, time.Minute)
	loginFailRule := ratelimit.RuleFromWindow(5, 15*time.Minute) // pagar brute-force per email
	refreshRule := ratelimit.RuleFromWindow(15, time.Minute)
	logoutRule := ratelimit.RuleFromWindow(10, time.Minute)
	logoutAllRule := ratelimit.RuleFromWindow(5, time.Minute)

	auth := api.Group("/auth")
	auth.Post("/register", middleware.LimitByIP(limiter, "register", registerRule), authHandler.Register)
	auth.Post("/login",
		middleware.LimitByIP(limiter, "login", loginIPRule),
		middleware.LimitFailedLoginByEmail(limiter, "login", loginFailRule),
		authHandler.Login,
	)
	auth.Post("/refresh", middleware.LimitByIP(limiter, "refresh", refreshRule), authHandler.Refresh)
	auth.Post("/logout", requireAuth, middleware.LimitByUser(limiter, "logout", logoutRule), authHandler.Logout)
	auth.Post("/logout-all", requireAuth, middleware.LimitByUser(limiter, "logout-all", logoutAllRule), requireActiveSession, authHandler.LogoutAll)
	api.Get("/me", requireAuth, authHandler.Me)

	// Device + notifikasi FCM.
	deviceRepo := repository.NewDeviceRepository(db)
	deviceHandler := handler.NewDeviceHandler(service.NewDeviceService(deviceRepo))
	notifHandler := handler.NewNotificationHandler(service.NewNotificationService(notif, deviceRepo))

	devices := api.Group("/devices", requireAuth, requireActiveSession)
	devices.Post("/", deviceHandler.Register)
	devices.Post("/activate", authHandler.ActivateDevice) // satu perangkat aktif per akun (§12.4)

	// Sync push-only dari HP Patient (§12.4, §14.9).
	syncHandler := handler.NewSyncHandler(service.NewSyncService(repository.NewSyncRepository(db)))
	api.Post("/sync", requireAuth, requireActiveSession, syncHandler.Sync)

	// Endpoint uji coba FCM. Mati secara default: user mana pun yang login bisa memakai kredensial
	// Firebase server untuk push ke token apa saja. Nyalakan dengan ENABLE_DEBUG_ENDPOINTS=true
	// hanya di mesin dev.
	if config.DebugEndpointsEnabled() {
		devices.Post("/:id/notifications", notifHandler.SendToDevice)
		app.Post("/api/send-notification", requireAuth, requireActiveSession, notifHandler.SendNotification)
	}
}
