package main

import (
	"app-kita/internal/config"
	"app-kita/internal/notifier"
	"app-kita/internal/routes"
	"log"
	"os"

	"github.com/gofiber/fiber/v3"
)

func main() {
	app := fiber.New()

	db := config.ConnectDB()

	notif := notifier.NewFCM(config.InitFirebase())
	jwtCfg := config.LoadJWT()
	rlStore := config.LoadRateLimitStorage()

	routes.SetupRoutes(app, db, notif, jwtCfg, rlStore)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Fatal(app.Listen(":" + port))
}
