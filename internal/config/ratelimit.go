package config

import (
	"log"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/storage/redis/v3"
)

// LoadRateLimitStorage memilih tempat penyimpanan penghitung rate limit.
//
// Default limiter Fiber menyimpan penghitung di memori proses: cukup untuk satu instance, tapi
// bocor saat API jalan lebih dari satu instance (tiap instance punya hitungan sendiri, jadi
// batas efektif terkali jumlah instance) dan hilang tiap restart. Dengan menaruhnya di Redis,
// semua instance berbagi satu sumber kebenaran dan hitungan bertahan melewati restart.
//
// Mengembalikan nil kalau REDIS_ADDR/REDIS_HOST tidak diset -- caller (routes) menafsirkan nil
// sebagai "pakai storage memori bawaan limiter", supaya dev lokal tidak wajib menyalakan Redis.
func LoadRateLimitStorage() fiber.Storage {
	host := getEnv("REDIS_HOST", "")
	if host == "" {
		log.Println("rate limit: REDIS_HOST kosong, pakai storage memori (cukup untuk 1 instance)")
		return nil
	}

	port, err := strconv.Atoi(getEnv("REDIS_PORT", "6379"))
	if err != nil {
		log.Fatalf("rate limit: REDIS_PORT bukan angka: %v", err)
	}
	db, err := strconv.Atoi(getEnv("REDIS_DB", "0"))
	if err != nil {
		log.Fatalf("rate limit: REDIS_DB bukan angka: %v", err)
	}

	// Reset: false -- jangan hapus isi Redis saat start; penghitung yang masih hidup harus tetap
	// berlaku walau instance API baru saja naik.
	store := redis.New(redis.Config{
		Host:     host,
		Port:     port,
		Username: getEnv("REDIS_USERNAME", ""),
		Password: getEnv("REDIS_PASSWORD", ""),
		Database: db,
		Reset:    false,
	})

	log.Printf("rate limit: pakai Redis di %s:%d (db %d)", host, port, db)
	return store
}
