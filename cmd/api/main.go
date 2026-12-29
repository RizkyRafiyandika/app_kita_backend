package main

import (
	// Database zona waktu tertanam di binary (§6.2). Server murni UTC dan tidak memanggil
	// LoadLocation, tapi ini jaring pengaman kalau suatu saat dibutuhkan di container ramping.
	_ "time/tzdata"

	"app-kita/internal/buildinfo"
	"app-kita/internal/cache"
	"app-kita/internal/config"
	"app-kita/internal/handler"
	"app-kita/internal/middleware"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"app-kita/internal/routes"
	"app-kita/internal/scheduler"
	"app-kita/internal/service"
	"context"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	httpShutdownTimeout   = 15 * time.Second
	workerShutdownTimeout = 10 * time.Second
)

func main() {
	// Log terstruktur JSON ke stdout -- bisa diparse agregator log, dan tiap baris http punya
	// request_id untuk korelasi (lihat middleware.AccessLog). Jika LOG_FILE diset (opsional di
	// dev lokal agar Promtail/Loki ikut membaca log `make run`), salinan JSON ditulis ke file itu.
	logWriter, closeLogFile := setupLogWriter()
	defer closeLogFile()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logWriter, nil)))

	telemetry := &handler.HTTPTelemetry{}
	app := fiber.New(fiber.Config{
		BodyLimit:        4 * 1024 * 1024,
		ReadTimeout:      15 * time.Second,
		WriteTimeout:     30 * time.Second,
		IdleTimeout:      60 * time.Second,
		TrustProxy:       true,
		TrustProxyConfig: fiber.TrustProxyConfig{Loopback: true, Private: true},
		ProxyHeader:      config.ProxyHeader(),
	})

	// Middleware global, urut: id korelasi -> recover panic -> access log -> HTTP counter ringan.
	app.Use(middleware.RequestID())
	app.Use(middleware.Recover())
	app.Use(middleware.AccessLog())
	app.Use(telemetry.Middleware())

	db := config.ConnectDB()
	config.SetActiveMonitoringPolicy(config.LoadMonitoringPolicy())
	notifier.UseTemplateSource(repository.NewNotificationTemplateRepository(db))

	notif := notifier.NewFCM(config.InitFirebase())
	mail := config.LoadMailer()
	jwtCfg := config.LoadJWT()

	bg, stopBg := context.WithCancel(context.Background())

	rdb := config.ConnectRedis(bg)
	cacheStore := cache.NewRedisStore(rdb, "appkita")
	locker := cache.NewRedisLocker(rdb, "appkita")
	limiter := config.LoadRateLimiter(bg, rdb)

	var redisPing handler.PingFunc
	if rdb != nil {
		redisPing = func(ctx context.Context) error { return rdb.Ping(ctx).Err() }
	}
	healthHandler := handler.NewHealthHandler(db, redisPing, cacheStore, telemetry)

	sweeper := scheduler.NewSweeper(db).WithLocker(locker, "lock:scheduler:sweeper", 50*time.Second)
	worker := scheduler.NewOutboxWorker(
		repository.NewOutboxRepository(db),
		repository.NewDeviceRepository(db),
		notif,
	)
	outboxBroadcaster := cache.NewOutboxBroadcaster(rdb, worker.Wake)
	notifier.SetOutboxWake(outboxBroadcaster.Wake)

	authRepo := repository.NewAuthRepository(db)
	manageSvc := service.NewManageService(repository.NewManageRepository(db), repository.NewFamilyLinkRepository(db))
	transferSvc := service.NewDeviceTransferService(authRepo, service.DeviceTransferConfig{})
	janitor := scheduler.NewJanitor(
		scheduler.JanitorJob{Name: "expire_proposals", Run: manageSvc.ExpireOverdue},
		scheduler.JanitorJob{Name: "purge_deleted_accounts",
			Run: service.NewAccountService(repository.NewAccountRepository(db)).PurgeDeleted},
		scheduler.JanitorJob{Name: "auto_approve_device_transfers", Run: transferSvc.AutoApproveDue},
		scheduler.JanitorJob{Name: "purge_device_transfer_packages", Run: transferSvc.PurgeExpiredPackages},
		scheduler.JanitorJob{Name: "purge_resolved_device_transfers", Run: transferSvc.PurgeResolvedTransfers},
		scheduler.JanitorJob{Name: "purge_expired_refresh_tokens", Run: func(ctx context.Context) (int, error) {
			n, err := authRepo.DeleteExpiredRefreshTokensBefore(ctx, time.Now().UTC().Add(-24*time.Hour))
			return int(n), err
		}},
		scheduler.JanitorJob{Name: "purge_email_otps",
			Run: service.NewEmailService(authRepo, mail, service.EmailConfig{}).PurgeExpiredOTPs},
	).WithLocker(locker, "lock:scheduler:janitor", 4*time.Minute)

	// Pantau seluruh background worker dengan WaitGroup agar selesai rapi saat graceful shutdown.
	var bgWG sync.WaitGroup
	runWorker := func(name string, fn func()) {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			fn()
			slog.Info("worker: berhenti dengan bersih", "worker", name)
		}()
	}
	runWorker("outbox_pubsub", func() { outboxBroadcaster.Subscribe(bg) })
	runWorker("sweeper", func() { sweeper.Start(bg, 60*time.Second) })
	runWorker("outbox_worker", func() { worker.Start(bg, 10*time.Second) })
	runWorker("janitor", func() { janitor.Start(bg, 5*time.Minute) })

	routes.SetupRoutesWithOptions(app, db, notif, mail, jwtCfg, limiter, routes.Options{
		Cache:  cacheStore,
		Health: healthHandler,
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Dengarkan sinyal berhenti OS (Ctrl+C / SIGINT atau Docker/Cloud SIGTERM).
	sigCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	listenErr := make(chan error, 1)
	go func() {
		bi := buildinfo.Current()
		slog.Info("server: mulai mendengarkan koneksi",
			"port", port,
			"version", bi.Version,
			"commit", bi.ShortCommit,
			"built_at", bi.BuiltAt,
		)
		if err := app.Listen(":" + port); err != nil {
			listenErr <- err
		}
	}()

	select {
	case err := <-listenErr:
		slog.Error("server: gagal menjalankan HTTP listener", "err", err)
		os.Exit(1)
	case <-sigCtx.Done():
		slog.Info("server: menerima sinyal berhenti, memulai graceful shutdown")
	}

	// 1. Tandai draining agar /readyz langsung balas 503 dan load balancer berhenti kirim trafik baru.
	healthHandler.SetDraining(true)

	// 2. Tutup listener HTTP dan tunggu request yang sedang diproses selesai (maks 15 detik).
	if err := app.ShutdownWithTimeout(httpShutdownTimeout); err != nil {
		slog.Error("server: HTTP shutdown melebihi batas waktu", "err", err)
	}

	// 3. Hentikan seluruh background worker dan tunggu siklus aktifnya selesai (termasuk melepas lock Redis).
	stopBg()
	waitWithTimeout(&bgWG, workerShutdownTimeout)

	// 4. Tutup koneksi Redis dan pool PostgreSQL dengan bersih.
	if rdb != nil {
		if err := rdb.Close(); err != nil {
			slog.Warn("redis: gagal menutup koneksi", "err", err)
		}
	}
	if sqlDB, err := db.DB(); err == nil {
		if err := sqlDB.Close(); err != nil {
			slog.Warn("postgres: gagal menutup pool", "err", err)
		}
	}

	slog.Info("server: berhenti dengan bersih")
}

func waitWithTimeout(wg *sync.WaitGroup, timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		slog.Warn("shutdown: sebagian worker belum selesai dalam batas waktu", "timeout", timeout.String())
	}
}

func setupLogWriter() (io.Writer, func()) {
	path := os.Getenv("LOG_FILE")
	if path == "" {
		return os.Stdout, func() {}
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return os.Stdout, func() {}
	}
	return io.MultiWriter(os.Stdout, f), func() { _ = f.Close() }
}
