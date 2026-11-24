package main

import (
	// Database zona waktu tertanam di binary (§6.2). Server murni UTC dan tidak memanggil
	// LoadLocation, tapi ini jaring pengaman kalau suatu saat dibutuhkan di container ramping.
	_ "time/tzdata"

	"app-kita/internal/config"
	"app-kita/internal/middleware"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"app-kita/internal/routes"
	"app-kita/internal/scheduler"
	"app-kita/internal/service"
	"context"
	"log"
	"log/slog"
	"os"
	"time"

	"github.com/gofiber/fiber/v3"
)

func main() {
	// Log terstruktur JSON ke stdout -- bisa diparse agregator log, dan tiap baris http punya
	// request_id untuk korelasi (lihat middleware.AccessLog).
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	app := fiber.New(fiber.Config{BodyLimit: 4 * 1024 * 1024})

	// Middleware global, urut: id korelasi dulu, lalu recover (menangkap panic handler), lalu
	// access log (mencatat status akhir termasuk 500 dari recover).
	app.Use(middleware.RequestID())
	app.Use(middleware.Recover())
	app.Use(middleware.AccessLog())

	db := config.ConnectDB()
	notifier.UseTemplateSource(repository.NewNotificationTemplateRepository(db))

	notif := notifier.NewFCM(config.InitFirebase())
	mail := config.LoadMailer()
	jwtCfg := config.LoadJWT()

	bg, stopBg := context.WithCancel(context.Background())
	defer stopBg()

	limiter := config.LoadRateLimiter(bg)
	sweeper := scheduler.NewSweeper(db)
	worker := scheduler.NewOutboxWorker(
		repository.NewOutboxRepository(db),
		repository.NewDeviceRepository(db),
		notif,
	)
	manageSvc := service.NewManageService(repository.NewManageRepository(db), repository.NewFamilyLinkRepository(db))
	transferSvc := service.NewDeviceTransferService(repository.NewAuthRepository(db), service.DeviceTransferConfig{})
	janitor := scheduler.NewJanitor(
		scheduler.JanitorJob{Name: "expire_proposals", Run: manageSvc.ExpireOverdue},
		scheduler.JanitorJob{Name: "purge_deleted_accounts",
			Run: service.NewAccountService(repository.NewAccountRepository(db)).PurgeDeleted},
		scheduler.JanitorJob{Name: "auto_approve_device_transfers", Run: transferSvc.AutoApproveDue},
		scheduler.JanitorJob{Name: "purge_device_transfer_packages", Run: transferSvc.PurgeExpiredPackages},
		scheduler.JanitorJob{Name: "purge_email_otps",
			Run: service.NewEmailService(repository.NewAuthRepository(db), mail, service.EmailConfig{}).PurgeExpiredOTPs},
	)
	go sweeper.Start(bg, 60*time.Second)
	go worker.Start(bg, 10*time.Second)
	go janitor.Start(bg, 5*time.Minute)

	routes.SetupRoutes(app, db, notif, mail, jwtCfg, limiter)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Fatal(app.Listen(":" + port))
}
