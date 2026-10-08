// migrate menjalankan migration goose dari folder migrations/ terhadap DSN yang sama dipakai
// aplikasi (internal/config.DSN). Ini satu-satunya jalur perubahan skema -- lihat PRD §13.2:
// migrasi wajib .sql berversi lewat goose, bukan GORM AutoMigrate.
//
//	go run ./cmd/migrate up            -> terapkan migration yang belum jalan
//	go run ./cmd/migrate down          -> mundur satu migration
//	go run ./cmd/migrate status        -> daftar migration + yang sudah/belum jalan
//	go run ./cmd/migrate redo          -> down lalu up untuk migration terakhir
//	go run ./cmd/migrate create <nama> -> bikin file migration kosong baru
package main

import (
	"app-kita/internal/config"
	"database/sql"
	"log"
	"os"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const migrationsDir = "migrations"

func main() {
	if len(os.Args) < 2 {
		log.Fatal("Pakai: go run ./cmd/migrate <up|down|status|redo|create> [argumen]")
	}
	cmd, args := os.Args[1], os.Args[2:]

	db, err := sql.Open("pgx", config.DSN())
	if err != nil {
		log.Fatalf("Gagal buka koneksi: %v", err)
	}
	defer db.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		log.Fatal(err)
	}

	if err := goose.Run(cmd, db, migrationsDir, args...); err != nil {
		log.Fatalf("goose %s gagal: %v", cmd, err)
	}
}
