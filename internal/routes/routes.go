package routes

import (
	"app-kita/internal/authn"
	"app-kita/internal/cache"
	"app-kita/internal/config"
	"app-kita/internal/handler"
	"app-kita/internal/mailer"
	"app-kita/internal/middleware"
	"app-kita/internal/notifier"
	"app-kita/internal/ratelimit"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// SetupRoutes memasang semua route.
//
// JEBAKAN FIBER: Group(prefix, middleware...) mendaftarkan middleware sebagai USE pada prefix itu,
// dan USE hanya berlaku untuk route yang terdaftar SESUDAHNYA. Karena itu:
//   - route admin didaftarkan SEBELUM grup /api/v1 supaya tidak ikut diwajibkan X-Device-ID;
//   - jangan pernah membuat api.Group("", requireAuth, ...) -- itu memasang requireAuth ke semua
//     route /api/v1 yang ditambahkan sesudahnya. Pasang middleware per route atau per prefix.
// Options menampung dependensi opsional lintas-fitur (cache Redis, health/readiness handler).
type Options struct {
	Cache  cache.Store
	Health *handler.HealthHandler
}

func SetupRoutes(app *fiber.App, db *gorm.DB, notif notifier.Notifier, mail mailer.Mailer, jwtCfg config.JWTConfig, limiter ratelimit.Limiter) {
	SetupRoutesWithOptions(app, db, notif, mail, jwtCfg, limiter, Options{})
}

// SetupRoutesWithCache menjaga kompatibilitas dengan pemanggil lama yang hanya mengirim cacheStore.
func SetupRoutesWithCache(app *fiber.App, db *gorm.DB, notif notifier.Notifier, mail mailer.Mailer, jwtCfg config.JWTConfig, limiter ratelimit.Limiter, cacheStore cache.Store) {
	SetupRoutesWithOptions(app, db, notif, mail, jwtCfg, limiter, Options{Cache: cacheStore})
}

// SetupRoutesWithOptions memasang seluruh route, probe liveness/readiness, cache, dan admin telemetry.
func SetupRoutesWithOptions(app *fiber.App, db *gorm.DB, notif notifier.Notifier, mail mailer.Mailer, jwtCfg config.JWTConfig, limiter ratelimit.Limiter, opts Options) {
	cacheStore := opts.Cache
	if cacheStore == nil {
		cacheStore = cache.NoopStore{}
	}
	health := opts.Health
	if health == nil {
		health = handler.NewHealthHandler(db, nil, cacheStore, nil)
	}

	app.Get("/health", health.Live)
	app.Get("/healthz", health.Live)  // liveness probe (PRD Lampiran A #1)
	app.Get("/readyz", health.Ready)  // readiness probe (cek draining + Postgres + Redis)

	// Admin (§17, Lampiran A #10): dijaga X-Admin-Key, tanpa X-Device-ID karena pemanggilnya
	// bukan instalasi aplikasi.
	canaryHandler := handler.NewCanaryHandler(service.NewCanaryService(repository.NewCanaryRepository(db)))
	adminHandler := handler.NewAdminHandler(service.NewMetricsService(repository.NewMetricsRepository(db)))
	admin := app.Group("/api/v1/admin", middleware.RequireAdminKey())
	admin.Get("/reliability", canaryHandler.Reliability)
	admin.Get("/metrics", adminHandler.Metrics)
	admin.Get("/runtime", health.Runtime)
	admin.Get("/prometheus", health.Prometheus)

	api := app.Group("/api/v1", middleware.RequireDeviceID())

	signer := authn.NewSigner(jwtCfg.Key, authn.Options{Issuer: jwtCfg.Issuer, Audience: jwtCfg.Audience})
	authSvc := service.NewAuthService(repository.NewAuthRepository(db), signer, service.AuthConfig{})
	authHandler := handler.NewAuthHandler(authSvc, signer.JWKS())
	requireAuth := middleware.RequireAuth(signer.Verifier())
	sessionCache := cache.NewSessionCache(authSvc, cacheStore, 0)
	cache.RegisterHooks(cacheStore, sessionCache)
	requireActiveSession := middleware.RequireActiveSession(sessionCache)

	app.Get("/.well-known/jwks.json", authHandler.JWKS)

	registerRule := ratelimit.RuleFromWindow(5, 10*time.Minute)
	loginIPRule := ratelimit.RuleFromWindow(10, time.Minute)
	loginFailRule := ratelimit.RuleFromWindow(5, 15*time.Minute) // pagar brute-force per email
	refreshRule := ratelimit.RuleFromWindow(15, time.Minute)
	logoutRule := ratelimit.RuleFromWindow(10, time.Minute)
	logoutAllRule := ratelimit.RuleFromWindow(5, time.Minute)
	deleteAccountRule := ratelimit.RuleFromWindow(5, 15*time.Minute) // tebakan password lewat DELETE /me
	claimIPRule := ratelimit.RuleFromWindow(5, time.Minute)          // §12.2
	claimUserRule := ratelimit.RuleFromWindow(20, time.Hour)         // §12.2
	transferRule := ratelimit.RuleFromWindow(5, time.Hour)           // permintaan pindah HP
	passwordRule := ratelimit.RuleFromWindow(5, 15*time.Minute)      // tebakan password lama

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
	auth.Post("/password", requireAuth, middleware.LimitByUser(limiter, "password", passwordRule), requireActiveSession, authHandler.ChangePassword)
	api.Get("/me", requireAuth, authHandler.Me)

	// Verifikasi email & lupa password lewat kode OTP (auth.md §1.13). Batas kirim kode (1/menit,
	// 5/jam per akun) dijaga service; middleware di sini membatasi tebakan dan spam per IP/user.
	emailHandler := handler.NewEmailHandler(service.NewEmailService(repository.NewAuthRepository(db), mail, service.EmailConfig{}))
	emailConfirmRule := ratelimit.RuleFromWindow(10, 15*time.Minute)
	forgotIPRule := ratelimit.RuleFromWindow(5, 15*time.Minute)
	resetIPRule := ratelimit.RuleFromWindow(10, 15*time.Minute)
	auth.Post("/email/verify/request", requireAuth, requireActiveSession, emailHandler.RequestVerification)
	auth.Post("/email/verify/confirm", requireAuth,
		middleware.LimitByUser(limiter, "email-verify-confirm", emailConfirmRule), requireActiveSession,
		emailHandler.ConfirmVerification)
	auth.Post("/password/forgot", middleware.LimitByIP(limiter, "password-forgot", forgotIPRule), emailHandler.ForgotPassword)
	auth.Post("/password/reset", middleware.LimitByIP(limiter, "password-reset", resetIPRule), emailHandler.ResetPassword)
	accountHandler := handler.NewAccountHandler(service.NewAccountService(repository.NewAccountRepository(db)))
	api.Delete("/me", requireAuth, middleware.LimitByUser(limiter, "delete-account", deleteAccountRule),
		requireActiveSession, accountHandler.Delete)

	// Device + notifikasi FCM.
	deviceRepo := repository.NewDeviceRepository(db)
	deviceHandler := handler.NewDeviceHandler(service.NewDeviceService(deviceRepo))
	notifHandler := handler.NewNotificationHandler(service.NewNotificationService(notif, deviceRepo))

	devices := api.Group("/devices", requireAuth, requireActiveSession)
	devices.Post("/", deviceHandler.Register)
	devices.Post("/activate", authHandler.ActivateDevice) // hanya kalau belum aktif di HP lain (§12.4)

	// Pindah HP dengan persetujuan HP lama (auth.md §1.11). /incoming didaftarkan sebelum /:id.
	transferHandler := handler.NewDeviceTransferHandler(
		service.NewDeviceTransferService(repository.NewAuthRepository(db), service.DeviceTransferConfig{}))
	devices.Post("/transfer", middleware.LimitByUser(limiter, "device-transfer", transferRule), transferHandler.Request)
	devices.Get("/transfer/incoming", transferHandler.Incoming)
	devices.Get("/transfer/:id", transferHandler.Get)
	devices.Post("/transfer/:id/approve", transferHandler.Approve)
	devices.Post("/transfer/:id/reject", transferHandler.Reject)
	devices.Post("/transfer/:id/cancel", transferHandler.Cancel)
	// Data obat yang ikut pindah (ciphertext untuk HP tujuan; server tidak bisa membukanya).
	devices.Get("/transfer/:id/package", transferHandler.Package)
	devices.Delete("/transfer/:id/package", transferHandler.AckPackage)
	// HP lama hilang / di-reset: HP baru membuktikan akses ke email akun lalu pindah seketika (tanpa data).
	devices.Post("/transfer/:id/email-code", emailHandler.RequestTransferCode)
	devices.Post("/transfer/:id/email-confirm",
		middleware.LimitByUser(limiter, "transfer-email-confirm", emailConfirmRule), emailHandler.ConfirmTransferCode)

	linkRepo := repository.NewFamilyLinkRepository(db)
	userRepo := repository.NewUserRepository(db)
	e2eeRepo := repository.NewFamilyE2EERepository(db)
	e2eeHandler := handler.NewFamilyE2EEHandler(service.NewFamilyE2EEService(e2eeRepo, linkRepo))
	devices.Post("/keys", e2eeHandler.RegisterDeviceKeys)

	// Sync push-only dari HP Patient (§12.4, §14.9).
	syncHandler := handler.NewSyncHandler(service.NewSyncServiceWithLinks(repository.NewSyncRepository(db), linkRepo))
	api.Post("/sync", requireAuth, requireActiveSession, syncHandler.Sync)

	// Cadangan otomatis terenkripsi (Zero-Knowledge E2EE Vault) + Kontak Pemulihan Keluarga.
	backupHandler := handler.NewBackupHandler(
		service.NewBackupService(repository.NewBackupRepository(db), linkRepo, e2eeRepo, userRepo),
	)
	backupRecoveryRule := ratelimit.RuleFromWindow(10, time.Hour)
	backup := api.Group("/backup", requireAuth, requireActiveSession)
	backup.Put("/vault", backupHandler.PutVault)
	backup.Get("/vault/meta", backupHandler.GetMeta)
	backup.Get("/vault", backupHandler.DownloadVault)
	backup.Delete("/vault", backupHandler.DeleteVault)
	backup.Post("/guardians", backupHandler.UploadGuardianKey)
	backup.Post("/recovery/requests", middleware.LimitByUser(limiter, "backup-recovery", backupRecoveryRule), backupHandler.CreateRecoveryRequest)
	backup.Get("/recovery/requests/incoming", backupHandler.ListIncomingRecoveryRequests)
	backup.Get("/recovery/requests/outgoing", backupHandler.ListOutgoingRecoveryRequests)
	backup.Post("/recovery/requests/:id/approve", backupHandler.ApproveRecoveryRequest)
	backup.Post("/recovery/requests/:id/reject", backupHandler.RejectRecoveryRequest)

	// Linking keluarga (§12.2, §12.6) + endpoint Observer read-only.
	manageRepo := repository.NewManageRepository(db)
	linkSvc := service.NewFamilyLinkServiceWithE2EE(linkRepo, userRepo, e2eeRepo)
	observedSvc := service.NewCachedObservedService(
		service.NewObservedServiceWithE2EE(
			linkRepo,
			repository.NewOccurrenceRepository(db),
			userRepo,
			deviceRepo,
			manageRepo,
			repository.NewControlVisitRepository(db),
			e2eeRepo,
		),
		cacheStore,
	)
	linkHandler := handler.NewFamilyLinkHandler(linkSvc, observedSvc)

	manageSvc := service.NewManageService(manageRepo, linkRepo)
	manageHandler := handler.NewManageHandler(manageSvc, linkSvc)

	// Aksi Patient yang mengubah relasi butuh sesi aktif (pencabutan login berlaku seketika).
	links := api.Group("/links", requireAuth, requireActiveSession)
	links.Post("/invite", linkHandler.Invite) // Patient: buat kode undangan
	links.Post("/claim",                      // Observer: tukar kode -> claimed
		middleware.LimitByIP(limiter, "link-claim", claimIPRule),
		middleware.LimitByUser(limiter, "link-claim", claimUserRule),
		linkHandler.Claim,
	)
	links.Post("/approve", linkHandler.Approve)        // Patient: claimed -> active
	links.Post("/reject", linkHandler.Reject)          // Patient: claimed -> revoked
	links.Post("/revoke", linkHandler.Revoke)          // Patient: active/claimed -> revoked (seketika)
	links.Post("/leave", linkHandler.Leave)            // Observer: berhenti memantau / batal klaim
	links.Get("/observers", linkHandler.ListObservers) // "Siapa yang memantau saya"
	links.Get("/key-targets", e2eeHandler.ListKeyTargets)
	links.Post("/:id/keys", e2eeHandler.UploadLinkKey)
	links.Post("/level", linkHandler.SetLevel)         // Patient: ubah level izin relasi aktif
	links.Post("/upgrade", manageHandler.UpgradeLink)  // = level MANAGE_LIMITED

	// Observer membaca data patient. ReBAC dicek service tiap request (revoke seketika), jadi cukup
	// lapis 3 (JWT) -- lihat docs/auth.md §1.9.
	api.Get("/family/overview", requireAuth, linkHandler.FamilyOverview)
	api.Post("/alerts/read-all", requireAuth, requireActiveSession, linkHandler.MarkAlertsReadAll)
	api.Get("/observed", requireAuth, linkHandler.ListObserved)
	api.Get("/observed/:patient_id/today", requireAuth, linkHandler.ObservedToday)
	api.Get("/observed/:patient_id/history", requireAuth, linkHandler.ObservedHistory)
	api.Post("/observed/:patient_id/offline-mute", requireAuth, requireActiveSession, linkHandler.SetObservedOfflineMute)

	// Alarm kenari (§8.6).
	api.Post("/canary", requireAuth, canaryHandler.Ingest)

	// Template teks notifikasi (docs/notification.md §10). App mengambil channel=local untuk
	// pengingat yang dirender di HP. Cukup JWT: isinya bukan data pengguna.
	templateHandler := handler.NewNotificationTemplateHandler(
		service.NewNotificationTemplateService(repository.NewNotificationTemplateRepository(db)))
	api.Get("/notification-templates", requireAuth, templateHandler.List)

	// Penanggung Jawab (§6.4, §14.11): PIN step-up + proposal.
	api.Post("/manage-pin", requireAuth, requireActiveSession, manageHandler.SetPin)
	api.Post("/proposals", requireAuth, requireActiveSession, manageHandler.CreateProposal)
	api.Get("/proposals/pending", requireAuth, requireActiveSession, manageHandler.ListPending)
	api.Patch("/proposals/:id", requireAuth, requireActiveSession, manageHandler.Resolve)

	// Endpoint uji coba FCM. Mati secara default: user mana pun yang login bisa memakai kredensial
	// Firebase server untuk push ke token apa saja. Nyalakan dengan ENABLE_DEBUG_ENDPOINTS=true
	// hanya di mesin dev.
	if config.DebugEndpointsEnabled() {
		devices.Post("/:id/notifications", notifHandler.SendToDevice)
		app.Post("/api/send-notification", requireAuth, requireActiveSession, notifHandler.SendNotification)
	}
}
