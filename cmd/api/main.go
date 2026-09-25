package main

import (
	"app-kita/internal/config"
	"app-kita/internal/routes"

	"github.com/gofiber/fiber/v3"
)

func main() {
	app := fiber.New()

	// Inisialisasi Database
	db := config.ConnectDB()

	// Daftarkan Routes
	routes.SetupRoutes(app, db)

	// Jalankan Server
	app.Listen(":8080")
}
