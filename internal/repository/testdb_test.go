package repository_test

import (
	"database/sql"
	"fmt"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// setupTestDB konek ke database test terpisah (bukan database_app_kita yang dipakai `make run`),
// jalanin migration goose sampai versi terbaru, lalu balikin *gorm.DB yang sudah siap pakai.
//
// Butuh Postgres jalan (`make db-up`). Kalau tidak bisa konek, test di-skip -- bukan gagal --
// supaya `go test ./...` tetap hijau di mesin tanpa Postgres (lihat §13.2: "tulis sendiri kalau
// risikonya rendah", testcontainers sengaja di luar scope, §22).
func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	host := envOr("TEST_DB_HOST", "localhost")
	port := envOr("TEST_DB_PORT", "5432")
	user := envOr("TEST_DB_USER", "postgres")
	password := envOr("TEST_DB_PASSWORD", "password_kamu")
	dbname := envOr("TEST_DB_NAME", "database_app_kita_test")

	dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=disable TimeZone=UTC",
		host, user, password, dbname, port)

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil || sqlDB.Ping() != nil {
		t.Skipf("Postgres test DB tidak bisa dijangkau (%s) -- jalankan `make db-up` dulu untuk test ini", dbname)
	}

	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("goose.SetDialect: %v", err)
	}
	// migrations/ relatif ke root modul, test jalan dari internal/repository -- naik dua level.
	if err := goose.Up(sqlDB, "../../migrations"); err != nil {
		t.Fatalf("goose.Up gagal menyiapkan skema test: %v", err)
	}
	sqlDB.Close()

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		TranslateError: true,
		Logger:         logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db
}

// withTx bungkus test dalam transaksi yang di-ROLLBACK otomatis di akhir -- isolasi antar test
// tanpa perlu TRUNCATE manual, dan tidak pernah menyisakan data di database_app_kita_test.
func withTx(t *testing.T, db *gorm.DB) *gorm.DB {
	t.Helper()
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
