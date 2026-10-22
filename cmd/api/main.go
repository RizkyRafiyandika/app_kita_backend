package main

import (
	// Database zona waktu tertanam di binary (§6.2). Server murni UTC dan tidak memanggil
	// LoadLocation, tapi ini jaring pengaman kalau suatu saat dibutuhkan di container ramping.
	_ "time/tzdata"

	"app-kita/internal/config"
	"app-kita/internal/middleware"
	"app-kita/internal/notifier"
	"app-kita/internal/routes"
	"context"
	"log"
	"log/slog"
	"os"

	"github.com/gofiber/fiber/v3"
)

func main() {
	// Log terstruktur JSON ke stdout -- bisa diparse agregator log, dan tiap baris http punya
	// request_id untuk korelasi (lihat middleware.AccessLog).
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	app := fiber.New()

	// Middleware global, urut: id korelasi dulu, lalu recover (menangkap panic handler), lalu
	// access log (mencatat status akhir termasuk 500 dari recover).
	app.Use(middleware.RequestID())
	app.Use(middleware.Recover())
	app.Use(middleware.AccessLog())

	db := config.ConnectDB()

	notif := notifier.NewFCM(config.InitFirebase())
	jwtCfg := config.LoadJWT()
	limiter := config.LoadRateLimiter(context.Background())

	routes.SetupRoutes(app, db, notif, jwtCfg, limiter)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Fatal(app.Listen(":" + port))
}
