package repository_test

import (
	"app-kita/internal/testdb"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 00026: patient_id proposal wajib sama dengan patient_id link-nya. Kolomnya bergantung transitif
// lewat link_id (3NF), jadi konsistensinya dijaga FK gabungan, bukan hanya oleh ManageService.
func TestEditProposal_PatientMustMatchLink(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	patient := testdb.User(t, tx)
	observer := testdb.User(t, tx)
	stranger := testdb.User(t, tx)
	link := testdb.Link(t, tx, patient, observer, "active", "MANAGE_LIMITED")

	insert := func(patientID string) error {
		now := time.Now().UTC()
		return tx.Exec(`INSERT INTO edit_proposals (id, patient_id, link_id, proposed_by, item_id, field, proposed_value, status, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, 'STOCK_COUNT', '{"stock_count":1}', 'pending', ?, ?)`,
			uuid.NewString(), patientID, link, observer, uuid.NewString(), now, now.Add(48*time.Hour)).Error
	}

	if err := insert(patient); err != nil {
		t.Fatalf("proposal dengan patient milik link-nya harus diterima: %v", err)
	}

	// Pelanggaran FK membatalkan transaksi Postgres; savepoint menjaga transaksi test tetap hidup.
	tx.SavePoint("mismatch")
	if err := insert(stranger); err == nil {
		t.Fatal("proposal dengan patient_id berbeda dari link-nya harus ditolak database")
	}
	tx.RollbackTo("mismatch")

	// Link dihapus: proposal ikut terhapus (CASCADE tetap berlaku lewat FK gabungan).
	if err := tx.Exec(`DELETE FROM family_links WHERE id = ?`, link).Error; err != nil {
		t.Fatalf("hapus link: %v", err)
	}
	var left int64
	tx.Raw(`SELECT count(*) FROM edit_proposals WHERE link_id = ?`, link).Scan(&left)
	if left != 0 {
		t.Fatalf("proposal harus ikut terhapus bersama link, sisa %d", left)
	}
}
