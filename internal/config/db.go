package config

import (
	"app-kita/internal/model"
	"fmt"
	"log"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func ConnectDB() *gorm.DB {
	host := getEnv("DB_HOST", "localhost")
	user := getEnv("DB_USER", "postgres")
	password := getEnv("DB_PASSWORD", "password_kamu")
	dbname := getEnv("DB_NAME", "database_app_kita")
	port := getEnv("DB_PORT", "5432")

	dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=disable TimeZone=Asia/Jakarta",
		host, user, password, dbname, port)

	// TranslateError: pelanggaran unique index jadi gorm.ErrDuplicatedKey, bukan error pgconn mentah.
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		log.Fatal("Gagal konek ke database: ", err)
	}

	fmt.Println("Koneksi ke PostgreSQL berhasil!")

	// Daftarkan model Anda di sini untuk AutoMigrate
	if err := db.AutoMigrate(
		&model.TemplateModel{},
		&model.User{},
		&model.Device{},
		&model.Session{},
		&model.RefreshToken{},
	); err != nil {
		log.Fatal("Gagal migrasi database: ", err)
	}

	// Access token pindah dari opaque (hash-nya di sessions) ke JWT. AutoMigrate tidak pernah
	// menghapus kolom, dan kolom lama NOT NULL akan menggagalkan INSERT sesi baru.
	for _, col := range []string{"access_token_hash", "access_expires_at"} {
		if db.Migrator().HasColumn(&model.Session{}, col) {
			if err := db.Migrator().DropColumn(&model.Session{}, col); err != nil {
				log.Fatalf("Gagal menghapus kolom lama sessions.%s: %v", col, err)
			}
		}
	}

	return db
}
