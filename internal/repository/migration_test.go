package repository_test

import (
	"app-kita/internal/testdb"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestMigrations_RoundTrip adalah versi otomatis dari "sengaja rusak -> merah -> benerin ->
// hijau" (§7.0 F0): down lalu up lagi harus balik ke versi yang sama persis. Kalau nanti ada
// migration baru yang Down-nya salah/gak lengkap, test ini merah sebelum nyampe production.
//
// Dijalankan pada schema sementara terisolasi agar goose.Down tidak pernah menghapus tabel di
// schema `public` saat package lain (routes, service, scheduler) berjalan paralel.
func TestMigrations_RoundTrip(t *testing.T) {
	sqlDB := testdb.OpenIsolatedSQL(t)

	before, err := goose.GetDBVersion(sqlDB)
	if err != nil {
		t.Fatalf("GetDBVersion: %v", err)
	}
	if before == 0 {
		t.Fatal("belum ada migration ter-apply -- cek setupTestDB")
	}

	if err := goose.Down(sqlDB, "../../migrations"); err != nil {
		t.Fatalf("down gagal -- migration versi %d punya Down yang rusak: %v", before, err)
	}
	afterDown, err := goose.GetDBVersion(sqlDB)
	if err != nil {
		t.Fatalf("GetDBVersion setelah down: %v", err)
	}
	if afterDown != before-1 {
		t.Fatalf("down harus mundur persis satu versi: %d -> %d, dapat %d", before, before-1, afterDown)
	}

	if err := goose.Up(sqlDB, "../../migrations"); err != nil {
		t.Fatalf("up ulang gagal setelah down -- migration versi %d tidak reentrant: %v", before, err)
	}
	restored, err := goose.GetDBVersion(sqlDB)
	if err != nil {
		t.Fatalf("GetDBVersion setelah up ulang: %v", err)
	}
	if restored != before {
		t.Fatalf("up ulang harus kembali ke versi %d, dapat %d", before, restored)
	}
}
