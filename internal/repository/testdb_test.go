package repository_test

import (
	"app-kita/internal/testdb"
	"testing"

	"gorm.io/gorm"
)

// setupTestDB konek ke database test terpisah dan menjalankan migration sampai versi terbaru.
// Di-skip kalau Postgres tidak bisa dijangkau. Detailnya di internal/testdb.
func setupTestDB(t *testing.T) *gorm.DB {
	return testdb.Open(t)
}

// withTx bungkus test dalam transaksi yang di-ROLLBACK otomatis di akhir -- isolasi antar test
// tanpa perlu TRUNCATE manual, dan tidak pernah menyisakan data di database_app_kita_test.
func withTx(t *testing.T, db *gorm.DB) *gorm.DB {
	return testdb.Tx(t, db)
}
