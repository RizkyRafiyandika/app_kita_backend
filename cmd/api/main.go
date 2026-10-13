package main

import (
	"app-kita/internal/config"
	"app-kita/internal/notifier"
	"app-kita/internal/routes"
	"context"
	"log"
	"os"

	"github.com/gofiber/fiber/v3"
)

func main() {
	app := fiber.New()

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
