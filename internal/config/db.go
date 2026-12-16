package config

import (
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DSN membangun koneksi Postgres dari environment. Fail-fast (§13.2): tidak ada kredensial
// default di kode -- server yang jalan dengan password contoh di production lebih buruk daripada
// server yang menolak start.
func DSN() string {
	var missing []string
	need := func(key string) string {
		v := os.Getenv(key)
		if v == "" {
			missing = append(missing, key)
		}
		return v
	}
	host := need("DB_HOST")
	user := need("DB_USER")
	password := need("DB_PASSWORD")
	dbname := need("DB_NAME")
	port := getEnv("DB_PORT", "5432")
	sslmode := getEnv("DB_SSLMODE", "disable")
	if len(missing) > 0 {
		log.Fatalf("Konfigurasi database belum lengkap, env berikut wajib diisi: %s\n"+
			"Salin .env.example ke .env, lalu jalankan lewat `make run` / `make migrate-up`.",
			strings.Join(missing, ", "))
	}

	return fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=%s TimeZone=UTC",
		host, user, password, dbname, port, sslmode)
}

func ConnectDB() *gorm.DB {
	dsn := DSN()

	// TranslateError: pelanggaran unique index jadi gorm.ErrDuplicatedKey, bukan error pgconn mentah.
	// Logger: hanya query lambat dan error sungguhan. "record not found" adalah alur normal
	// (cek keberadaan relasi, proposal, dll.), bukan error, jadi tidak dicatat.
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		TranslateError: true,
		Logger: logger.New(log.New(os.Stdout, "", log.LstdFlags), logger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  logger.Warn,
			IgnoreRecordNotFoundError: true,
		}),
	})
	if err != nil {
		log.Fatal("Gagal konek ke database: ", err)
	}

	// Batasi connection pool secara eksplisit supaya lonjakan trafik tidak menghabiskan max_connections Postgres.
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(25)
		sqlDB.SetMaxIdleConns(10)
		sqlDB.SetConnMaxLifetime(30 * time.Minute)
		sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	}

	slog.Info("postgres: terhubung", "max_open_conns", 25, "max_idle_conns", 10)
	return db
}
