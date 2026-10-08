package config

import (
	"fmt"
	"log"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func DSN() string {
	host := getEnv("DB_HOST", "localhost")
	user := getEnv("DB_USER", "postgres")
	password := getEnv("DB_PASSWORD", "password_kamu")
	dbname := getEnv("DB_NAME", "database_app_kita")
	port := getEnv("DB_PORT", "5432")

	return fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=disable TimeZone=UTC",
		host, user, password, dbname, port)
}

func ConnectDB() *gorm.DB {
	dsn := DSN()

	// TranslateError: pelanggaran unique index jadi gorm.ErrDuplicatedKey, bukan error pgconn mentah.
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		log.Fatal("Gagal konek ke database: ", err)
	}

	fmt.Println("Koneksi ke PostgreSQL berhasil!")

	return db
}
