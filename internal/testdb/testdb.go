// Package testdb menyiapkan Postgres asli untuk test integrasi. Hanya diimpor dari file _test.go.
//
// Butuh Postgres jalan (`make db-up`). Kalau tidak bisa dijangkau, test di-skip -- bukan gagal --
// supaya `go test ./...` tetap hijau di mesin tanpa Postgres (testcontainers sengaja di luar
// scope, PRD §22).
package testdb

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Kunci advisory Postgres untuk menserialisasi goose.Up lintas-proses saat `go test ./...`
// menjalankan banyak package secara paralel terhadap database test kosong di CI.
const migrationAdvisoryLockID int64 = 7482910451

var (
	migrateMu    sync.Mutex
	migratedDSNs = map[string]bool{}
)

func baseDSN() string {
	// connect_timeout: tanpa ini, Postgres yang port-nya terbuka tapi tidak membalas (mis. Docker
	// Desktop di-pause) membuat Ping menggantung sampai test timeout 10 menit, bukan di-skip.
	return fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=disable TimeZone=UTC connect_timeout=3",
		envOr("TEST_DB_HOST", "localhost"),
		envOr("TEST_DB_USER", "postgres"),
		envOr("TEST_DB_PASSWORD", "password_kamu"),
		envOr("TEST_DB_NAME", "database_app_kita_test"),
		envOr("TEST_DB_PORT", "5432"),
	)
}

func ensureMigrated(t *testing.T, dsn string) {
	t.Helper()
	migrateMu.Lock()
	defer migrateMu.Unlock()

	if migratedDSNs[dsn] {
		return
	}

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Skip("Postgres test DB tidak bisa dijangkau -- jalankan `make db-up` dulu untuk test ini")
	}
	// 1 koneksi tunggal menjamin pg_advisory_lock, goose.Up, dan pg_advisory_unlock berjalan di
	// sesi Postgres yang sama persis.
	sqlDB.SetMaxOpenConns(1)
	if sqlDB.Ping() != nil {
		_ = sqlDB.Close()
		t.Skip("Postgres test DB tidak bisa dijangkau -- jalankan `make db-up` dulu untuk test ini")
	}
	defer sqlDB.Close()

	if _, err := sqlDB.Exec("SELECT pg_advisory_lock($1)", migrationAdvisoryLockID); err != nil {
		t.Fatalf("pg_advisory_lock gagal: %v", err)
	}
	defer func() { _, _ = sqlDB.Exec("SELECT pg_advisory_unlock($1)", migrationAdvisoryLockID) }()

	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("goose.SetDialect: %v", err)
	}
	if err := goose.Up(sqlDB, migrationsDir()); err != nil {
		t.Fatalf("goose.Up gagal menyiapkan skema test: %v", err)
	}
	migratedDSNs[dsn] = true
}

// Open konek ke database test terpisah (bukan database_app_kita yang dipakai `make run`),
// menjalankan migration goose sampai versi terbaru secara aman lintas-proses, lalu mengembalikan *gorm.DB.
func Open(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := baseDSN()
	ensureMigrated(t, dsn)

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		TranslateError: true,
		Logger:         logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	t.Cleanup(func() {
		if raw, err := db.DB(); err == nil {
			_ = raw.Close()
		}
	})
	return db
}

// OpenIsolatedSQL membuat schema sementara terpisah di Postgres lalu menerapkan seluruh migrasi
// di schema tersebut. Dipakai test destruktif (seperti goose.Down) agar tidak mengganggu schema
// `public` yang dipakai test package lain secara paralel.
func OpenIsolatedSQL(t *testing.T) *sql.DB {
	t.Helper()
	dsn := baseDSN()

	adminDB, err := sql.Open("pgx", dsn)
	if err != nil || adminDB.Ping() != nil {
		if adminDB != nil {
			_ = adminDB.Close()
		}
		t.Skip("Postgres test DB tidak bisa dijangkau -- jalankan `make db-up` dulu untuk test ini")
	}

	schema := "mig_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := adminDB.Exec("CREATE SCHEMA " + schema); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE SCHEMA %s gagal: %v", schema, err)
	}

	isoDB, err := sql.Open("pgx", dsn+" search_path="+schema)
	if err != nil {
		_, _ = adminDB.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
		_ = adminDB.Close()
		t.Fatalf("buka koneksi schema terisolasi: %v", err)
	}
	isoDB.SetMaxOpenConns(1)

	t.Cleanup(func() {
		_ = isoDB.Close()
		_, _ = adminDB.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
		_ = adminDB.Close()
	})

	var current string
	if err := isoDB.QueryRow("SELECT current_schema()").Scan(&current); err != nil || current != schema {
		t.Fatalf("isolasi schema gagal: current_schema=%q, mau %q (err=%v)", current, schema, err)
	}

	migrateMu.Lock()
	defer migrateMu.Unlock()
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("goose.SetDialect: %v", err)
	}
	if err := goose.Up(isoDB, migrationsDir()); err != nil {
		t.Fatalf("goose.Up di schema terisolasi %s gagal: %v", schema, err)
	}
	return isoDB
}

// Tx membungkus test dalam transaksi yang di-ROLLBACK otomatis di akhir. Transaksi yang dibuka
// kode di dalamnya menjadi SAVEPOINT, jadi semantik rollback-nya tetap sama dengan produksi.
func Tx(t *testing.T, db *gorm.DB) *gorm.DB {
	t.Helper()
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

// User membuat satu baris users dan mengembalikan id-nya.
func User(t *testing.T, db *gorm.DB) string {
	t.Helper()
	id := uuid.NewString()
	if err := db.Exec(`INSERT INTO users (id, email, password_hash, display_name, created_at)
		VALUES (?, ?, 'x', 'Test', now())`, id, id+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return id
}

// Device membuat satu device aktif milik userID.
func Device(t *testing.T, db *gorm.DB, userID string, lastSeen time.Time) string {
	t.Helper()
	id := uuid.NewString()
	if err := db.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at)
		VALUES (?, ?, '1.0', true, ?)`, id, userID, lastSeen).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}
	return id
}

// Link membuat relasi patient<-observer dengan status dan level tertentu, mengembalikan id-nya.
func Link(t *testing.T, db *gorm.DB, patientID, observerID, status, level string) string {
	t.Helper()
	id := uuid.NewString()
	if err := db.Exec(`INSERT INTO family_links (id, patient_id, observer_id, permission_level, status, created_at, activated_at)
		VALUES (?, ?, ?, ?, ?, now(), now())`, id, patientID, observerID, level, status).Error; err != nil {
		t.Fatalf("seed link: %v", err)
	}
	return id
}

func migrationsDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "migrations")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
