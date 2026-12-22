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
	// Bungkus dalam transaksi agar baris test tidak bocor ke paket lain yang berjalan paralel
	// melawan database_app_kita_test (mencegah flake FOR UPDATE SKIP LOCKED).
	return testdb.Tx(t, testdb.Open(t))
}

// seedUser membuat user yang HP-nya baru saja sync (last_sync_at = now): data dosis yang sudah
// tutup dianggap segar, jadi sweeper boleh menyimpulkan. Pakai markStale untuk kasus HP offline.
func seedUser(t *testing.T, db *gorm.DB, horizonDays int) string {
	t.Helper()
	id := uuid.NewString()
	if err := db.Exec(`INSERT INTO users (id, email, password_hash, created_at, horizon_until, last_sync_at)
		VALUES (?, ?, 'x', now(), now() + make_interval(days => ?), now())`,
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
	return seedOccAt(t, db, patientID, deviceID, deliveryState, outcome, time.Now().UTC().Add(-age), notify)
}

func seedOccAt(t *testing.T, db *gorm.DB, patientID, deviceID, deliveryState, outcome string, due time.Time, notify bool) string {
	t.Helper()
	occID := uuid.NewString()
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

// markStale: sync terakhir HP Patient 2 jam lalu, sebelum jendela dosis 3 jam lalu tutup.
func markStale(t *testing.T, db *gorm.DB, userID string) {
	t.Helper()
	if err := db.Exec(`UPDATE users SET last_sync_at = now() - interval '2 hours' WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("mark stale: %v", err)
	}
}

// markSynced: HP Patient baru saja sync (mis. menjawab sync_request).
func markSynced(t *testing.T, db *gorm.DB, userID string) {
	t.Helper()
	if err := db.Exec(`UPDATE users SET last_sync_at = now() WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("mark synced: %v", err)
	}
}

type occStamps struct {
	SweptAt         *time.Time
	SyncRequestedAt *time.Time
	NoReportAt      *time.Time
}

func stamps(t *testing.T, db *gorm.DB, occID string) occStamps {
	t.Helper()
	var s occStamps
	if err := db.Raw(`SELECT swept_at, sync_requested_at, no_report_at FROM occurrences WHERE id = ?`, occID).
		Scan(&s).Error; err != nil {
		t.Fatalf("baca stempel occurrence: %v", err)
	}
	return s
}

func syncRequests(t *testing.T, db *gorm.DB, patientID string) []model.NotificationOutbox {
	t.Helper()
	var rows []model.NotificationOutbox
	if err := db.Where("target_user_id = ? AND payload->'data'->>'type' = ?", patientID, model.NotifSyncRequest).
		Find(&rows).Error; err != nil {
		t.Fatalf("baca sync_request: %v", err)
	}
	return rows
}

func tick(t *testing.T, sw *scheduler.Sweeper) {
	t.Helper()
	if _, err := sw.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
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
	// §9.4: pesan MISSED menyebut nama Patient dan jamnya, bukan tuduhan "belum minum". Judul
	// diawali nama Patient karena Observer bisa memantau lebih dari satu orang.
	if row.Payload.Title != "Ibu belum menandai obat 07:00" {
		t.Fatalf("title = %q", row.Payload.Title)
	}
	if !strings.HasPrefix(row.Payload.Body, "Pengingat obat jam 07:00 sudah tampil di HP Ibu, tapi belum ditandai.") {
		t.Fatalf("body = %q", row.Payload.Body)
	}
	if row.Payload.Data["priority"] != model.PriorityNormal || row.Payload.Data["channel"] != model.AndroidChannelFamilyAlert {
		t.Fatalf("obat tanpa prioritas: priority NORMAL, channel family_alert; dapat %v", row.Payload.Data)
	}
}

// Obat URGENT: varian template ".urgent", label obat ikut tampil, dan channel Android yang lebih
// keras supaya keluarga cepat tahu.
func TestSweeper_Overdue_UrgentItemUsesUrgentTemplate(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	db.Exec(`UPDATE users SET display_name = 'Ibu' WHERE id = ?`, patient)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOverdueOcc(t, db, patient, dev, model.DeliveryShown)
	if err := db.Exec(`INSERT INTO shared_items (id, patient_id, public_label, priority)
		SELECT item_id, patient_id, 'Obat jantung', 'URGENT' FROM occurrences WHERE id = ?`, occID).Error; err != nil {
		t.Fatalf("seed shared_item: %v", err)
	}
	seedActiveLink(t, db, patient, observer)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	tick(t, scheduler.NewSweeper(db))

	var row model.NotificationOutbox
	if err := db.First(&row, "dedupe_key = ?", occID+":"+observer+":"+model.StatusMissed).Error; err != nil {
		t.Fatalf("outbox MISSED tidak ditulis: %v", err)
	}
	if row.Payload.Title != "Penting: Ibu belum menandai obat 07:00" {
		t.Fatalf("title = %q", row.Payload.Title)
	}
	if !strings.HasPrefix(row.Payload.Body, "Obat jantung ditandai penting.") {
		t.Fatalf("body harus menyebut label obat: %q", row.Payload.Body)
	}
	if row.Payload.Data["priority"] != model.PriorityUrgent || row.Payload.Data["channel"] != model.AndroidChannelFamilyAlertUrgent {
		t.Fatalf("obat URGENT: priority URGENT, channel family_alert_urgent; dapat %v", row.Payload.Data)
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
	occID := seedOverdueOcc(t, db, patient, dev, model.DeliveryShown)
	markStale(t, db, patient) // data basi pun: tidak ada yang perlu dikabari, HP tidak dibangunkan
	// tidak ada seedActiveLink -> tidak ada observer
	t.Cleanup(func() { cleanupUsers(t, db, patient) })

	sw := scheduler.NewSweeper(db)
	n, err := sw.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n != 0 {
		t.Fatalf("tanpa observer tidak boleh ada outbox (termasuk sync_request), enqueue %d", n)
	}
	if stamps(t, db, occID).SweptAt == nil {
		t.Fatal("tetap harus ditandai swept supaya tidak dibaca ulang")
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
	if !strings.Contains(row.Payload.Title, "HP belum mengirim kabar") || !strings.Contains(row.Payload.Body, "lebih dari 12 jam") ||
		row.Payload.Data["last_seen_at"] == "" || row.Payload.Data["channel"] != model.AndroidChannelFamilyAlert {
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

// P2: data basi (HP belum sync sejak jendela tutup) -> jangan menyimpulkan. Minta HP sync dulu
// lewat data message ber-TTL, dan jangan kabari keluarga apa pun selama masa tunggu.
func TestSweeper_StaleData_RequestsSyncFirst(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOcc(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, 3*time.Hour, true)
	seedActiveLink(t, db, patient, observer)
	markStale(t, db, patient)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	tick(t, sw)

	if n := outboxCount(db, occID); n != 0 {
		t.Fatalf("data basi tidak boleh langsung dikabarkan ke keluarga, dapat %d", n)
	}
	reqs := syncRequests(t, db, patient)
	if len(reqs) != 1 {
		t.Fatalf("mau 1 sync_request ke HP Patient, dapat %d", len(reqs))
	}
	if p := reqs[0].Payload; p.Title != "" || p.Body != "" || p.TTLSeconds != 600 {
		t.Fatalf("sync_request harus data message tanpa tampilan dengan TTL 600 detik, dapat %+v", p)
	}
	if st := stamps(t, db, occID); st.SyncRequestedAt == nil || st.SweptAt != nil || st.NoReportAt != nil {
		t.Fatalf("mau sync_requested_at terisi, belum swept/no_report, dapat %+v", st)
	}

	// Masih dalam masa tunggu: tick berikutnya tidak menulis apa pun.
	tick(t, sw)
	if n := outboxCount(db, occID); n != 0 || len(syncRequests(t, db, patient)) != 1 {
		t.Fatalf("selama masa tunggu tidak boleh ada kabar atau sync_request baru")
	}
}

// HP menjawab sync_request (sync, walau tanpa perubahan): data segar -> MISSED yang yakin.
func TestSweeper_StaleData_PhoneAnswers_ConcludesMissed(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOcc(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, 3*time.Hour, true)
	seedActiveLink(t, db, patient, observer)
	markStale(t, db, patient)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	tick(t, sw)
	markSynced(t, db, patient)
	tick(t, sw)

	var row model.NotificationOutbox
	if err := db.First(&row, "dedupe_key = ?", occID+":"+observer+":"+model.StatusMissed).Error; err != nil {
		t.Fatalf("setelah HP menjawab, MISSED harus ditulis: %v", err)
	}
	if stamps(t, db, occID).SweptAt == nil {
		t.Fatal("harus swept setelah disimpulkan")
	}
}

// HP menjawab dengan dosis yang ternyata sudah diminum saat offline: keluarga tidak dikabari apa
// pun -- inilah tuduhan palsu yang dicegah.
func TestSweeper_StaleData_PhoneAnswersTaken_NoAlert(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOcc(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, 3*time.Hour, true)
	seedActiveLink(t, db, patient, observer)
	markStale(t, db, patient)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	sw := scheduler.NewSweeper(db)
	tick(t, sw)
	db.Exec(`UPDATE occurrences SET outcome = 'TAKEN', acted_at = due_at + interval '5 minutes' WHERE id = ?`, occID)
	markSynced(t, db, patient)
	tick(t, sw)
	tick(t, sw)

	if n := outboxCount(db, occID); n != 0 {
		t.Fatalf("dosis yang ternyata diminum tidak boleh dikabarkan, dapat %d", n)
	}
}

// HP tidak menjawab dalam masa tunggu: "belum ada kabar" (bukan tuduhan), lalu kabar susulan
// dengan status sebenarnya saat datanya akhirnya masuk.
func TestSweeper_NoAnswer_NoReportThenLateReport(t *testing.T) {
	cases := []struct {
		name, outcome, wantStatus, wantBody string
	}{
		{"ternyata diminum", model.OutcomeTaken, model.StatusTaken, "Kabar susulan: obat jam 07:00 ditandai sudah diminum."},
		{"memang terlewat", model.OutcomeNone, model.StatusMissed, "Kabar susulan: pengingat obat jam 07:00 sudah tampil, tapi memang belum ditandai."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTestDB(t)
			patient := seedUser(t, db, 7)
			db.Exec(`UPDATE users SET display_name = 'Ibu' WHERE id = ?`, patient)
			observer := seedUser(t, db, 7)
			dev := seedDevice(t, db, patient, time.Now())
			occID := seedOcc(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, 3*time.Hour, true)
			seedActiveLink(t, db, patient, observer)
			markStale(t, db, patient)
			t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

			sw := scheduler.NewSweeper(db)
			tick(t, sw) // sync_request
			db.Exec(`UPDATE occurrences SET sync_requested_at = now() - interval '11 minutes' WHERE id = ?`, occID)
			tick(t, sw) // masa tunggu habis

			var noReport model.NotificationOutbox
			if err := db.First(&noReport, "dedupe_key = ?", occID+":"+observer+":"+model.NotifNoReport).Error; err != nil {
				t.Fatalf("NO_REPORT harus ditulis setelah masa tunggu: %v", err)
			}
			if !strings.HasPrefix(noReport.Payload.Body, "HP Ibu belum mengirim kabar untuk obat jam 07:00.") ||
				noReport.Payload.Data["last_sync_at"] == "" {
				t.Fatalf("payload NO_REPORT kurang: %+v", noReport.Payload)
			}
			if n := outboxCount(db, occID); n != 1 {
				t.Fatalf("hanya NO_REPORT, tanpa MISSED/UNREMINDED, dapat %d baris", n)
			}
			if st := stamps(t, db, occID); st.NoReportAt == nil || st.SweptAt != nil {
				t.Fatalf("mau no_report_at terisi dan belum swept (menunggu susulan), dapat %+v", st)
			}

			tick(t, sw) // HP masih diam: tidak ada kabar baru
			if n := outboxCount(db, occID); n != 1 {
				t.Fatalf("selama HP diam tidak boleh ada kabar baru, dapat %d", n)
			}

			// Data telat masuk.
			db.Exec(`UPDATE occurrences SET outcome = ?, acted_at = CASE WHEN ? = 'TAKEN' THEN due_at + interval '5 minutes' END WHERE id = ?`,
				tc.outcome, tc.outcome, occID)
			markSynced(t, db, patient)
			tick(t, sw)

			var late model.NotificationOutbox
			if err := db.First(&late, "dedupe_key = ?", occID+":"+observer+":"+model.NotifLateReport).Error; err != nil {
				t.Fatalf("kabar susulan harus ditulis: %v", err)
			}
			if late.Payload.Data["status"] != tc.wantStatus || late.Payload.Body != tc.wantBody {
				t.Fatalf("susulan salah: status=%s body=%q", late.Payload.Data["status"], late.Payload.Body)
			}
			if tc.outcome == model.OutcomeTaken && late.Payload.Data["acted_at"] == "" {
				t.Fatal("susulan TAKEN harus membawa acted_at")
			}
			if stamps(t, db, occID).SweptAt == nil {
				t.Fatal("harus swept setelah kabar susulan")
			}

			tick(t, sw)
			if n := outboxCount(db, occID); n != 2 {
				t.Fatalf("satu NO_REPORT + satu susulan, tidak lebih; dapat %d", n)
			}
		})
	}
}

// Tiga obat jam yang sama cukup membangunkan HP sekali.
func TestSweeper_SyncRequest_OnePerClosingMinute(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	due := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Minute)
	occs := []string{
		seedOccAt(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, due, true),
		seedOccAt(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, due, true),
		seedOccAt(t, db, patient, dev, model.DeliveryUnknown, model.OutcomeNone, due, true),
	}
	seedActiveLink(t, db, patient, observer)
	markStale(t, db, patient)
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	tick(t, scheduler.NewSweeper(db))

	if n := len(syncRequests(t, db, patient)); n != 1 {
		t.Fatalf("mau 1 sync_request untuk 3 dosis yang tutup bersamaan, dapat %d", n)
	}
	for _, id := range occs {
		if stamps(t, db, id).SyncRequestedAt == nil {
			t.Fatalf("occurrence %s harus ditandai sync_requested_at", id)
		}
	}
}

// Dosis yang menunggu susulan lebih dari batas umur kabar ditutup tanpa kabar: HP yang diam selama
// itu sudah dikabarkan lewat CONTACT_LOST.
func TestSweeper_AwaitingReport_TooOld_SettledSilently(t *testing.T) {
	db := setupTestDB(t)
	patient := seedUser(t, db, 7)
	observer := seedUser(t, db, 7)
	dev := seedDevice(t, db, patient, time.Now())
	occID := seedOcc(t, db, patient, dev, model.DeliveryShown, model.OutcomeNone, 30*time.Hour, true)
	db.Exec(`UPDATE occurrences SET sync_requested_at = now() - interval '27 hours', no_report_at = now() - interval '27 hours' WHERE id = ?`, occID)
	seedActiveLink(t, db, patient, observer)
	markSynced(t, db, patient) // data akhirnya masuk, tapi sudah terlalu basi untuk susulan
	t.Cleanup(func() { cleanupUsers(t, db, patient, observer) })

	tick(t, scheduler.NewSweeper(db))

	if n := outboxCount(db, occID); n != 0 {
		t.Fatalf("susulan yang terlalu basi tidak boleh dikirim, dapat %d", n)
	}
	if stamps(t, db, occID).SweptAt == nil {
		t.Fatal("harus swept supaya tidak dibaca ulang")
	}
}
