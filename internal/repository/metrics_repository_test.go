package repository_test

import (
	"app-kita/internal/repository"
	"app-kita/internal/testdb"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Data ditaruh di tahun 2001 supaya baris dari test lain (waktu sekarang) tidak ikut terhitung.
func TestMetricsRepository_ProductMetrics(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	since := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2001, 2, 1, 0, 0, 0, 0, time.UTC)
	day := time.Date(2001, 1, 10, 0, 0, 0, 0, time.UTC)

	patient := testdb.User(t, tx)
	observer := testdb.User(t, tx)
	dev := testdb.Device(t, tx, patient, day)
	link := testdb.Link(t, tx, patient, observer, "active", "MANAGE_LIMITED")
	tx.Exec(`UPDATE users SET last_sync_at = ? WHERE id = ?`, now, patient) // data segar

	// Patient kedua belum pernah sync sejak jendelanya tutup: dosisnya NO_REPORT, bukan UNREMINDED.
	offline := testdb.User(t, tx)
	offlineDev := testdb.Device(t, tx, offline, day)

	closesAt := map[string]time.Time{} // occurrence id -> jendela tutup (due_at + 120 menit)
	occOf := func(patientID, deviceID, outcome, delivery string) string {
		id := uuid.NewString()
		closesAt[id] = day.Add(120 * time.Minute)
		tx.Exec(`INSERT INTO occurrences (id, patient_id, item_id, due_at, window_min, local_label, local_date, delivery_state, outcome, origin_device)
			VALUES (?, ?, ?, ?, 120, '07:00', ?, ?, ?, ?)`, id, patientID, uuid.NewString(), day, day, delivery, outcome, deviceID)
		day = day.Add(time.Minute) // slot unik
		return id
	}
	occ := func(outcome, delivery string) string { return occOf(patient, dev, outcome, delivery) }
	occ("TAKEN", "SHOWN")
	missed := occ("NONE", "SHOWN")
	unreminded := occ("NONE", "UNKNOWN")
	occ("TAKEN", "SHOWN")
	noReport := occOf(offline, offlineDev, "NONE", "UNKNOWN")

	alert := func(occID, kind string, delay time.Duration) {
		closed := closesAt[occID]
		tx.Exec(`INSERT INTO notification_outbox (id, target_user_id, payload, dedupe_key, created_at, sent_at)
			VALUES (?, ?, ?::jsonb, ?, ?, ?)`, uuid.NewString(), observer,
			`{"title":"t","body":"b","data":{"type":"`+kind+`","occurrence_id":"`+occID+`"}}`,
			uuid.NewString(), closed, closed.Add(delay))
	}
	alert(missed, "MISSED", 2*time.Minute)
	alert(noReport, "NO_REPORT", 6*time.Minute)
	alert(unreminded, "UNREMINDED", 10*time.Minute)
	alert(missed, "LATE_REPORT", 3*time.Hour) // susulan: bukan kabar pertama, tidak dihitung

	proposal := func(status string, after time.Duration) {
		created := time.Date(2001, 1, 5, 0, 0, 0, 0, time.UTC)
		tx.Exec(`INSERT INTO edit_proposals (id, patient_id, link_id, proposed_by, item_id, field, proposed_value, status, created_at, expires_at, resolved_at)
			VALUES (?, ?, ?, ?, ?, 'STOCK_COUNT', '{"stock_count":1}', ?, ?, ?, ?)`,
			uuid.NewString(), patient, link, observer, uuid.NewString(), status, created, created.Add(48*time.Hour), created.Add(after))
	}
	proposal("applied", time.Hour)
	proposal("rejected", 47*time.Hour)
	proposal("expired", 48*time.Hour)
	proposal("cancelled", time.Hour) // revoke: tidak dihitung

	m, err := repository.NewMetricsRepository(tx).ProductMetrics(ctx, since, now)
	if err != nil {
		t.Fatalf("ProductMetrics: %v", err)
	}
	// 5 tutup, 1 di antaranya NO_REPORT: persentase UNREMINDED dihitung dari 4 yang diketahui.
	if m.Doses.Closed != 5 || m.Doses.Unreminded != 1 || m.Doses.NoReport != 1 || m.Doses.UnremindedPercent != 25 {
		t.Fatalf("doses = %+v, mau 5 tutup / 1 unreminded / 1 no_report / 25%%", m.Doses)
	}
	if m.ObserverAlerts.Total != 3 || m.ObserverAlerts.Unreminded != 1 || m.ObserverAlerts.NoReport != 1 {
		t.Fatalf("alerts = %+v, mau 3 kabar pertama (tanpa susulan)", m.ObserverAlerts)
	}
	if m.ObserverAlerts.DelayP50Sec == nil || *m.ObserverAlerts.DelayP50Sec != 360 {
		t.Fatalf("delay p50 mau 360 detik (median 2, 6, dan 10 menit), dapat %v", m.ObserverAlerts.DelayP50Sec)
	}
	if m.Proposals.Total != 3 || m.Proposals.ConfirmedWithin48h != 2 {
		t.Fatalf("proposals = %+v, mau 3 dinilai / 2 dikonfirmasi", m.Proposals)
	}
}
