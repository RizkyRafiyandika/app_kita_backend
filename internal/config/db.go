package config

import (
	"app-kita/internal/model"
	"fmt"
	"log"
	"os"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func getEnv(key, defaultValue string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultValue
}

func ConnectDB() *gorm.DB {
	host := getEnv("DB_HOST", "localhost")
	user := getEnv("DB_USER", "postgres")
	password := getEnv("DB_PASSWORD", "password_kamu")
	dbname := getEnv("DB_NAME", "database_app_kita")
	port := getEnv("DB_PORT", "5432")

	dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=disable TimeZone=Asia/Jakarta",
		host, user, password, dbname, port)

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		log.Fatal("Gagal konek ke database: ", err)
	}

	fmt.Println("Koneksi ke PostgreSQL berhasil!")

	// Daftarkan model Anda di sini untuk AutoMigrate
	if err := db.AutoMigrate(&model.TemplateModel{}); err != nil {
		log.Fatal("Gagal migrasi database: ", err)
	}

	return db
}
