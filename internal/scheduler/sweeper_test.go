package scheduler_test

import (
	"app-kita/internal/model"
	"app-kita/internal/scheduler"
	"app-kita/internal/testdb"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func setupTestDB(t *testing.T) *gorm.DB {
	return testdb.Open(t)
}

func seedUser(t *testing.T, db *gorm.DB, horizonDays int) string {
	t.Helper()
	id := uuid.NewString()
	if err := db.Exec(`INSERT INTO users (id, email, password_hash, created_at, horizon_until)
		VALUES (?, ?, 'x', now(), now() + make_interval(days => ?))`,
		id, id+"@test.local", horizonDays).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return id
}

func seedDevice(t *testing.T, db *gorm.DB, userID string, lastSeen time.Time) string {
	t.Helper()
	id := uuid.NewString()
	// App versi baru: mendukung delivery_state, jadi sweeper boleh menyimpulkan (§9.4).
	if err := db.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at, capabilities)
		VALUES (?, ?, '1.0', true, ?, '{delivery_state}')`, id, userID, lastSeen).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}
	return id
}

// seedOverdueOcc membuat occurrence yang jatuh tempo 6 jam lalu (jendela 2 jam sudah lewat),
// belum ditandai. deliveryState menentukan MISSED (SHOWN) vs UNREMINDED (UNKNOWN).
func seedOverdueOcc(t *testing.T, db *gorm.DB, patientID, deviceID, deliveryState string) string {
	return seedOcc(t, db, patientID, deviceID, deliveryState, model.OutcomeNone, 6*time.Hour, true)
}

func seedOcc(t *testing.T, db *gorm.DB, patientID, deviceID, deliveryState, outcome string, age time.Duration, notify bool) string {
	t.Helper()
	occID := uuid.NewString()
	due := time.Now().UTC().Add(-age)
	var firedAt *time.Time
	if deliveryState == model.DeliveryShown {
		firedAt = &due
	}
	if err := db.Exec(`INSERT INTO occurrences
		(id, patient_id, item_id, due_at, window_min, local_label, local_date, delivery_state, fired_at, outcome, notify_observer, origin_device, client_rev)
		VALUES (?, ?, ?, ?, 120, '07:00', ?, ?, ?, ?, ?, ?, 1)`,
		occID, patientID, uuid.NewString(), due, due.Format("2006-01-02"), deliveryState, firedAt, outcome, notify, deviceID).Error; err != nil {
		t.Fatalf("seed occurrence: %v", err)
	}
	return occID
}

func outboxCount(db *gorm.DB, occID string) int64 {
	var n int64
	db.Model(&model.NotificationOutbox{}).Where("dedupe_key LIKE ?", occID+":%").Count(&n)
	return n
}

func sweptAt(t *testing.T, db *gorm.DB, occID string) *time.Time {
	t.Helper()
	var occ model.Occurrence
	var swept struct{ SweptAt *time.Time }
	if err := db.Model(&occ).Select("swept_at").Where("id = ?", occID).Scan(&swept).Error; err != nil {
		t.Fatalf("baca swept_at: %v", err)
	}
	return swept.SweptAt
}

// seedActiveLink membuat relasi aktif patient<-observer.
func seedActiveLink(t *testing.T, db *gorm.DB, patientID, observerID string) {
	t.Helper()
	if err := db.Exec(`INSERT INTO family_links (id, patient_id, observer_id, permission_level, status, created_at, activated_at)
		VALUES (?, ?, ?, 'VIEW_BASIC', 'active', now(), now())`,
		uuid.NewString(), patientID, observerID).Error; err != nil {
		t.Fatalf("seed link: %v", err)
	}
}

func cleanupUsers(t *testing.T, db *gorm.DB, ids ...string) {
	t.Helper()
	for _, id := range ids {
		db.Exec(`DELETE FROM notification_outbox WHERE target_user_id = ?`, id)
		db.Exec(`DELETE FROM family_links WHERE patient_id = ? OR observer_id = ?`, id, id)
		db.Exec(`DELETE FROM occurrences WHERE patient_id = ?`, id)
		db.Exec(`DELETE FROM devices WHERE user_id = ?`, id)
		db.Exec(`DELETE FROM users WHERE id = ?`, id)
	}
}

func TestSweeper_Overdue_EnqueuesPerObserver_Missed(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	db.Exec(`UPDATE users SET display_name = 'Ibu' WHERE id = ?`, patient)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOverdueOcc(t, db, patient, dev, model.DeliveryShown) // SHOWN -> MISSED
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	n, err := sw.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n != 1 {
		t.Fatalf("enqueue %d, mau 1 (satu observer)", n)
	}

	var row model.NotificationOutbox
	if err := db.First(&row, "dedupe_key = ?", occID+":"+observer+":"+model.StatusMissed).Error; err != nil {
		t.Fatalf("outbox MISSED untuk observer tidak ditulis: %v", err)
	}
	if row.TargetUserID != observer {
		t.Fatalf("target = %s, mau observer %s", row.TargetUserID, observer)
	}
	if row.Payload.Data["type"] != model.StatusMissed {
		t.Fatalf("type = %s, mau MISSED", row.Payload.Data["type"])
	}
	// §9.4: pesan MISSED menyebut nama Patient dan jamnya, bukan tuduhan "belum minum".
	if row.Payload.Body != "Ibu belum menandai obat jam 07:00." {
		t.Fatalf("body = %q", row.Payload.Body)
	}
}

func TestSweeper_Overdue_Unreminded(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOverdueOcc(t, db, patient, dev, model.DeliveryUnknown) // UNKNOWN -> UNREMINDED
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	if _, err := sw.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	var row model.NotificationOutbox
	if err := db.First(&row, "dedupe_key = ?", occID+":"+observer+":"+model.StatusUnreminded).Error; err != nil {
		t.Fatalf("outbox UNREMINDED tidak ditulis: %v", err)
	}
	if row.Payload.Data["type"] != model.StatusUnreminded {
		t.Fatalf("type = %s, mau UNREMINDED", row.Payload.Data["type"])
	}
}

func TestSweeper_Overdue_NoObserver_NoOutbox(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	seedOverdueOcc(t, db, patient, dev, model.DeliveryShown)
	// tidak ada seedActiveLink -> tidak ada observer
	t.Cleanup(func() { cleanupUsers(t, db, patient) })

	sw := scheduler.NewSweeper(db)
	n, err := sw.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n != 0 {
		t.Fatalf("tanpa observer tidak boleh ada outbox, enqueue %d", n)
	}
}

func TestSweeper_Overdue_IdempotentAcrossTicks(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOverdueOcc(t, db, patient, dev, model.DeliveryShown)
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	_, _ = sw.Tick(context.Background())
	_, _ = sw.Tick(context.Background())

	var count int64
	db.Model(&model.NotificationOutbox{}).
		Where("dedupe_key = ?", occID+":"+observer+":"+model.StatusMissed).Count(&count)
	if count != 1 {
		t.Fatalf("dua tick -> %d baris, mau 1 (idempoten)", count)
	}
}

// M1: occurrence yang sudah ditimbang tidak dibaca ulang. Bukti: outbox-nya dihapus, tapi tick
// berikutnya tetap tidak menulis ulang -- yang menahan adalah swept_at, bukan dedupe_key.
func TestSweeper_Overdue_SweptOnlyOnce(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOverdueOcc(t, db, patient, dev, model.DeliveryShown)
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	if _, err := sw.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if sweptAt(t, db, occID) == nil {
		t.Fatal("swept_at harus terisi setelah tick")
	}
	db.Exec(`DELETE FROM notification_outbox WHERE target_user_id = ?`, observer)
	if _, err := sw.Tick(context.Background()); err != nil {
		t.Fatalf("Tick kedua: %v", err)
	}
	if n := outboxCount(db, occID); n != 0 {
		t.Fatalf("occurrence yang sudah di-sweep tidak boleh dikabarkan lagi, dapat %d", n)
	}
}

// Dosis yang ditunda lalu dibiarkan tetap dikabarkan: occurrence_status() menurunkannya MISSED.
func TestSweeper_Snoozed_IsReported(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOcc(t, db, patient, dev, model.DeliveryShown, model.OutcomeSnoozed, 6*time.Hour, true)
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	if _, err := scheduler.NewSweeper(db).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n := outboxCount(db, occID); n != 1 {
		t.Fatalf("SNOOZED yang dibiarkan harus dikabarkan sekali, dapat %d", n)
	}
}

// Tiga keadaan di mana sweeper menimbang occurrence (swept_at terisi) tapi TIDAK mengabarkan.
func TestSweeper_SweptButNotReported(t *testing.T) {
	cases := []struct {
		name     string
		caps     string
		age      time.Duration
		notify   bool
		whyQuiet string
	}{
		{"notify_observer false", "{delivery_state}", 6 * time.Hour, false, "Patient memilih tidak dikabarkan (§5.2)"},
		{"app tanpa capability", "{}", 6 * time.Hour, true, "app versi lama: jangan menyimpulkan (§9.4)"},
		{"terlalu basi", "{delivery_state}", 72 * time.Hour, true, "unggah awal riwayat lama tidak boleh membanjiri keluarga"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTestDB(t)
			patient := seedUser(t, db, 7)
			observer := seedUser(t, db, 7)
			dev := seedDevice(t, db, patient, time.Now())
			db.Exec(`UPDATE devices SET capabilities = ? WHERE id = ?`, tc.caps, dev)
			occID := seedOcc(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, tc.age, tc.notify)
			seedActiveLink(t, db, patient, observer)
			t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

			if _, err := scheduler.NewSweeper(db).Tick(context.Background()); err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if n := outboxCount(db, occID); n != 0 {
				t.Fatalf("%s: tidak boleh ada outbox, dapat %d", tc.whyQuiet, n)
			}
			if sweptAt(t, db, occID) == nil {
				t.Fatalf("%s: tetap harus ditandai swept supaya tidak dibaca ulang", tc.whyQuiet)
			}
		})
	}
}

func TestSweeper_ContactLost_StaleDevice(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	// device terakhir terlihat 13 jam lalu -> melewati ambang 12 jam.
	dev := seedDevice(t, db, patient, time.Now().Add(-13*time.Hour))
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	if _, err := sw.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	var row model.NotificationOutbox
	if err := db.First(&row, "target_user_id = ? AND payload->'data'->>'type' = ?", observer, "CONTACT_LOST").Error; err != nil {
		t.Fatalf("CONTACT_LOST tidak ditulis: %v", err)
	}
	if row.Payload.Data["device_id"] != dev {
		t.Fatalf("device_id payload = %s, mau %s", row.Payload.Data["device_id"], dev)
	}
	if !strings.Contains(row.Payload.Body, "belum mengirim kabar") || row.Payload.Data["last_seen_at"] == "" {
		t.Fatalf("payload CONTACT_LOST kurang: %+v", row.Payload)
	}
}

func TestSweeper_ContactLost_FreshDevice_NoOutbox(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	seedDevice(t, db, patient, time.Now()) // baru terlihat -> bukan stale
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	n, err := sw.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n != 0 {
		t.Fatalf("device segar tidak boleh memicu CONTACT_LOST, enqueue %d", n)
	}
}

func TestSweeper_Start_TicksThenStopsOnCancel(t *testing.T) {
	db := setupTestDB(t)
	sw := scheduler.NewSweeper(db)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sw.Start(ctx, 5*time.Millisecond)
		close(done)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Start tidak berhenti setelah ctx dibatalkan")
	}
}
