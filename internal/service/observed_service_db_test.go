package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"app-kita/internal/testdb"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// localShift: selisih jam lokal Patient dalam test. Dipilih supaya tanggal lokal "sekarang"
// SELALU berbeda dari tanggal UTC, apa pun jam test dijalankan -- kalau sama, test H3 akan
// lolos juga terhadap kode lama yang memakai tanggal UTC.
var localShift = func() time.Duration {
	if time.Now().UTC().Hour() >= 11 {
		return 13 * time.Hour // mis. Pasifik; jam UTC >= 11 -> tanggal lokal = besok
	}
	return -11 * time.Hour // jam UTC < 11 -> tanggal lokal = kemarin
}()

// seedLocalOcc menulis occurrence seperti hasil materialisasi klien: due_at UTC, sedangkan
// local_date dan local_label adalah jam dinding Patient (UTC + localShift).
func seedLocalOcc(t *testing.T, db *gorm.DB, patientID, deviceID, itemID string, dueAt time.Time, outcome, delivery string, notify bool) string {
	t.Helper()
	local := dueAt.Add(localShift)
	id := uuid.NewString()
	if err := db.Exec(`INSERT INTO occurrences
		(id, patient_id, item_id, due_at, window_min, local_label, local_date, delivery_state, outcome, notify_observer, origin_device, client_rev)
		VALUES (?, ?, ?, ?, 120, ?, ?, ?, ?, ?, ?, 1)`,
		id, patientID, itemID, dueAt, local.Format("15:04"), local.Format("2006-01-02"),
		delivery, outcome, notify, deviceID).Error; err != nil {
		t.Fatalf("seed occurrence: %v", err)
	}
	return id
}

type observedFixture struct {
	tx                         *gorm.DB
	svc                        service.ObservedService
	patient, observer, link    string
	device, item               string
	todayLocal, yesterdayLocal string
}

func newObservedFixture(t *testing.T, level string) observedFixture {
	t.Helper()
	tx := testdb.Tx(t, testdb.Open(t))
	f := observedFixture{tx: tx}
	f.patient = testdb.User(t, tx)
	f.observer = testdb.User(t, tx)
	f.device = testdb.Device(t, tx, f.patient, time.Now())
	f.link = testdb.Link(t, tx, f.patient, f.observer, model.LinkActive, level)
	f.item = uuid.NewString()
	label := "Obat tekanan darah"
	if err := tx.Exec(`INSERT INTO shared_items (id, patient_id, public_label, is_active, updated_at) VALUES (?, ?, ?, true, now())`,
		f.item, f.patient, label).Error; err != nil {
		t.Fatalf("seed item: %v", err)
	}
	tx.Exec(`UPDATE users SET last_sync_at = now(), horizon_until = now() + interval '14 days' WHERE id = ?`, f.patient)

	nowMinute := time.Now().UTC().Truncate(time.Minute)
	f.todayLocal = nowMinute.Add(localShift).Format("2006-01-02")
	f.yesterdayLocal = nowMinute.Add(localShift).AddDate(0, 0, -1).Format("2006-01-02")

	f.svc = service.NewObservedService(
		repository.NewFamilyLinkRepository(tx), repository.NewOccurrenceRepository(tx),
		repository.NewUserRepository(tx), repository.NewDeviceRepository(tx))
	return f
}

// H3: "hari ini" adalah tanggal lokal Patient, diturunkan dari occurrence-nya sendiri -- bukan
// tanggal UTC server.
func TestObservedDB_Today_UsesPatientLocalDate(t *testing.T) {
	f := newObservedFixture(t, model.LevelViewBasic)
	ctx := context.Background()
	nowMinute := time.Now().UTC().Truncate(time.Minute)

	todayOcc := seedLocalOcc(t, f.tx, f.patient, f.device, f.item, nowMinute.Add(-time.Minute), model.OutcomeTaken, model.DeliveryShown, true)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, nowMinute.Add(-24*time.Hour), model.OutcomeTaken, model.DeliveryShown, true)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, nowMinute.Add(-2*time.Minute), model.OutcomeNone, model.DeliveryShown, false) // disembunyikan

	got, err := f.svc.Today(ctx, f.observer, f.patient, "")
	if err != nil {
		t.Fatalf("Today: %v", err)
	}
	if utcDate := time.Now().UTC().Format("2006-01-02"); utcDate == f.todayLocal {
		t.Fatalf("fixture salah: tanggal lokal %s harus beda dari tanggal UTC", f.todayLocal)
	}
	if got.Date != f.todayLocal || got.DateSource != service.DateInferred {
		t.Fatalf("mau tanggal lokal %s (inferred), dapat %s (%s)", f.todayLocal, got.Date, got.DateSource)
	}
	if len(got.Items) != 1 || got.Items[0].OccurrenceID != todayOcc {
		t.Fatalf("mau hanya dosis hari ini yang notify_observer, dapat %+v", got.Items)
	}
	// View Basic tidak melihat label obat maupun item_id (§12.3).
	if got.Items[0].PublicLabel != nil || got.Items[0].ItemID != "" {
		t.Fatalf("VIEW_BASIC tidak boleh melihat label/item: %+v", got.Items[0])
	}

	byQuery, err := f.svc.Today(ctx, f.observer, f.patient, f.yesterdayLocal)
	if err != nil || byQuery.DateSource != service.DateFromQuery || len(byQuery.Items) != 1 {
		t.Fatalf("?date= kemarin: %+v err=%v", byQuery, err)
	}
	if _, err := f.svc.Today(ctx, f.observer, f.patient, "14-10-2026"); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("date salah format harus ErrValidation, dapat %v", err)
	}
}

func TestObservedDB_ViewFull_SeesLabel(t *testing.T) {
	f := newObservedFixture(t, model.LevelViewFull)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, time.Now().UTC().Truncate(time.Minute), model.OutcomeNone, model.DeliveryUnknown, true)

	got, err := f.svc.Today(context.Background(), f.observer, f.patient, "")
	if err != nil || len(got.Items) != 1 {
		t.Fatalf("Today: %+v err=%v", got, err)
	}
	if got.Items[0].PublicLabel == nil || *got.Items[0].PublicLabel != "Obat tekanan darah" || got.Items[0].ItemID != f.item {
		t.Fatalf("VIEW_FULL harus melihat label + item_id: %+v", got.Items[0])
	}
}

// M7: layar Observer tidak boleh kosong tanpa penjelasan.
func TestObservedDB_ContactStates(t *testing.T) {
	ctx := context.Background()

	f := newObservedFixture(t, model.LevelViewBasic)
	got, _ := f.svc.Today(ctx, f.observer, f.patient, "")
	if got.Contact.State != model.ContactOK || !got.Contact.ScheduleCoversDate || got.Contact.LastSeenAt == nil {
		t.Fatalf("mau OK + jadwal tercakup, dapat %+v", got.Contact)
	}

	f.tx.Exec(`UPDATE devices SET last_seen_at = now() - interval '13 hours' WHERE id = ?`, f.device)
	if got, _ = f.svc.Today(ctx, f.observer, f.patient, ""); got.Contact.State != model.ContactLost {
		t.Fatalf("device diam 13 jam harus CONTACT_LOST, dapat %s", got.Contact.State)
	}

	f.tx.Exec(`UPDATE devices SET is_active = false WHERE id = ?`, f.device)
	if got, _ = f.svc.Today(ctx, f.observer, f.patient, ""); got.Contact.State != model.ContactNoDevice {
		t.Fatalf("tanpa device aktif harus NO_ACTIVE_DEVICE, dapat %s", got.Contact.State)
	}

	f.tx.Exec(`UPDATE users SET last_sync_at = NULL, horizon_until = NULL WHERE id = ?`, f.patient)
	if got, _ = f.svc.Today(ctx, f.observer, f.patient, ""); got.Contact.State != model.ContactNeverSynced || got.Contact.ScheduleCoversDate {
		t.Fatalf("belum pernah sync harus NEVER_SYNCED tanpa jadwal, dapat %+v", got.Contact)
	}
}

func TestObservedDB_Authorization(t *testing.T) {
	f := newObservedFixture(t, model.LevelViewBasic)
	ctx := context.Background()

	if _, err := f.svc.Today(ctx, f.observer, "bukan-uuid", ""); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("patient_id bukan UUID harus ErrValidation, dapat %v", err)
	}
	stranger := testdb.User(t, f.tx)
	if _, err := f.svc.Today(ctx, stranger, f.patient, ""); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("tanpa relasi harus forbidden, dapat %v", err)
	}

	// Bacaan yang lolos tercatat untuk "Siapa yang memantau saya" (M8).
	if _, err := f.svc.Today(ctx, f.observer, f.patient, ""); err != nil {
		t.Fatalf("Today: %v", err)
	}
	var link model.FamilyLink
	f.tx.First(&link, "id = ?", f.link)
	if link.LastViewedAt == nil {
		t.Fatal("last_viewed_at harus terisi setelah Observer membaca")
	}

	f.tx.Exec(`UPDATE family_links SET status = 'revoked' WHERE id = ?`, f.link)
	if _, err := f.svc.Today(ctx, f.observer, f.patient, ""); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("setelah revoke harus forbidden, dapat %v", err)
	}
}

// M14: Observer bisa mendaftar orang yang dia pantau; relasi yang dicabut hilang diam-diam.
func TestObservedDB_List(t *testing.T) {
	f := newObservedFixture(t, model.LevelViewBasic)
	other := testdb.User(t, f.tx)
	testdb.Link(t, f.tx, other, f.observer, model.LinkRevoked, model.LevelViewBasic)

	views, err := f.svc.List(context.Background(), f.observer)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(views) != 1 || views[0].PatientID != f.patient || views[0].PatientName != "Test" {
		t.Fatalf("mau satu patient aktif dengan nama, dapat %+v", views)
	}
}

func TestObservedDB_History_CountsAndLevelCap(t *testing.T) {
	ctx := context.Background()
	f := newObservedFixture(t, model.LevelViewBasic)
	// Ditambatkan ke jam 12:00 lokal kemarin, bukan now-24h: kalau test jalan tepat lewat tengah
	// malam lokal, now-25h dan now-26h jatuh ke dua hari lalu dan rincian "kemarin" kurang.
	yesterdayNoon, _ := time.Parse("2006-01-02 15:04", f.yesterdayLocal+" 12:00")
	base := yesterdayNoon.Add(-localShift)

	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, base, model.OutcomeTaken, model.DeliveryShown, true)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, base.Add(-time.Hour), model.OutcomeNone, model.DeliveryShown, true)     // MISSED
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, base.Add(-2*time.Hour), model.OutcomeNone, model.DeliveryUnknown, true) // UNREMINDED

	got, err := f.svc.History(ctx, f.observer, f.patient, 30)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(got.Days) != 7 || got.To != f.todayLocal {
		t.Fatalf("VIEW_BASIC dibatasi 7 hari sampai hari ini, dapat %d hari s/d %s", len(got.Days), got.To)
	}
	if got.Totals.Taken != 1 || got.Totals.Missed != 1 || got.Totals.Unreminded != 1 {
		t.Fatalf("hitungan salah: %+v", got.Totals)
	}
	// §8.5: UNREMINDED keluar dari penyebut -> 1 / (1 + 1) = 0.5.
	if got.Adherence == nil || *got.Adherence != 0.5 {
		t.Fatalf("adherence mau 0.5, dapat %v", got.Adherence)
	}
	for _, d := range got.Days {
		if len(d.Items) != 0 {
			t.Fatalf("VIEW_BASIC hanya ringkasan, tanpa rincian dosis: %+v", d)
		}
	}

	f.tx.Exec(`UPDATE family_links SET permission_level = 'VIEW_FULL' WHERE id = ?`, f.link)
	full, err := f.svc.History(ctx, f.observer, f.patient, 30)
	if err != nil || len(full.Days) != 30 || len(full.Days[28].Items) != 3 {
		t.Fatalf("VIEW_FULL: 30 hari dengan rincian kemarin, dapat %d hari err=%v", len(full.Days), err)
	}
}

// HP Patient belum sync sejak jendela dosis kemarin tutup: yang belum ditandai tampil NO_REPORT
// ("belum ada kabar"), bukan MISSED/UNREMINDED, dan keluar dari penyebut adherence.
func TestObservedDB_StaleData_ShowsNoReport(t *testing.T) {
	ctx := context.Background()
	f := newObservedFixture(t, model.LevelViewFull)

	yesterdayNoon, _ := time.Parse("2006-01-02 15:04", f.yesterdayLocal+" 12:00")
	base := yesterdayNoon.Add(-localShift)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, base, model.OutcomeTaken, model.DeliveryShown, true)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, base.Add(-time.Hour), model.OutcomeNone, model.DeliveryShown, true)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, base.Add(-2*time.Hour), model.OutcomeNone, model.DeliveryUnknown, true)
	// Sync terakhir sebelum dosis pertama jatuh tempo.
	f.tx.Exec(`UPDATE users SET last_sync_at = ? WHERE id = ?`, base.Add(-3*time.Hour), f.patient)

	got, err := f.svc.History(ctx, f.observer, f.patient, 30)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if got.Totals.Taken != 1 || got.Totals.NoReport != 2 || got.Totals.Missed != 0 || got.Totals.Unreminded != 0 {
		t.Fatalf("data basi harus NO_REPORT, dapat %+v", got.Totals)
	}
	if got.Adherence == nil || *got.Adherence != 1 {
		t.Fatalf("adherence hanya dari yang diketahui: 1/1, dapat %v", got.Adherence)
	}
	statuses := map[string]int{}
	for _, d := range got.Days {
		for _, it := range d.Items {
			statuses[it.Status]++
		}
	}
	if statuses[model.StatusNoReport] != 2 || statuses[model.StatusTaken] != 1 {
		t.Fatalf("status per item salah: %v", statuses)
	}
}

func TestObservedDB_History_StreakAndAdherencePercent(t *testing.T) {
	ctx := context.Background()
	f := newObservedFixture(t, model.LevelViewFull)

	todayNoon, _ := time.Parse("2006-01-02 15:04", f.todayLocal+" 12:00")
	// 2 hari beruntun sempurna (kemarin & 2 hari lalu), hari ke-3 missed -> streak = 2.
	// Hari ini ada 1 pending -> dilewati (tidak memutus streak kemarin).
	day0 := todayNoon.Add(-localShift)
	day1 := todayNoon.AddDate(0, 0, -1).Add(-localShift)
	day2 := todayNoon.AddDate(0, 0, -2).Add(-localShift)
	day3 := todayNoon.AddDate(0, 0, -3).Add(-localShift)

	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, day0.Add(2*time.Hour), model.OutcomeNone, model.DeliveryUnknown, true) // upcoming hari ini
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, day1, model.OutcomeTaken, model.DeliveryShown, true)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, day2, model.OutcomeTaken, model.DeliveryShown, true)
	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, day3, model.OutcomeNone, model.DeliveryShown, true) // missed

	got, err := f.svc.History(ctx, f.observer, f.patient, 7)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if got.StreakDays != 2 {
		t.Fatalf("streak mau 2, dapat %d", got.StreakDays)
	}
	// 2 taken / (2 taken + 1 missed) -> 2 * 100 / 3 = 66% (selaras rumus integer client)
	if got.AdherencePercent == nil || *got.AdherencePercent != 66 {
		t.Fatalf("adherence_percent mau 66, dapat %v", got.AdherencePercent)
	}
}

func TestObservedDB_OverviewAndMarkAlertsRead(t *testing.T) {
	ctx := context.Background()
	f := newObservedFixture(t, model.LevelViewFull)

	// Buat device patient diam 13 jam (CONTACT_LOST) -> deterministik memicu need_check_count = 1 kapan pun test berjalan.
	f.tx.Exec(`UPDATE devices SET last_seen_at = now() - interval '13 hours' WHERE id = ?`, f.device)

	ov, err := f.svc.Overview(ctx, f.observer)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if len(ov.Observed) != 1 || ov.Summary.WatchingCount != 1 || ov.Summary.ConnectedPeopleCount != 1 {
		t.Fatalf("mau 1 observed di overview, dapat %+v", ov)
	}
	if _, ok := ov.ObservedToday[f.patient]; !ok {
		t.Fatalf("observed_today harus memuat patient %s", f.patient)
	}
	if ov.Summary.NeedCheckCount != 1 {
		t.Fatalf("patient CONTACT_LOST harus terhitung need_check_count=1, dapat %+v", ov.Summary)
	}
	if ov.AlertsReadAt != nil {
		t.Fatalf("sebelum dibaca, alerts_read_at harus nil, dapat %v", ov.AlertsReadAt)
	}

	readAt, err := f.svc.MarkAlertsRead(ctx, f.observer)
	if err != nil || readAt.IsZero() {
		t.Fatalf("MarkAlertsRead: %v %v", readAt, err)
	}
	if ov2, err := f.svc.Overview(ctx, f.observer); err != nil || ov2.AlertsReadAt == nil {
		t.Fatalf("setelah MarkAlertsRead, alerts_read_at harus terisi: %+v err=%v", ov2, err)
	}
}

// PRD §8.5: obat terarsip (shared_items.is_active = false) tidak masuk adherence riwayat berjalan.
func TestObservedDB_History_ExcludesArchivedItems(t *testing.T) {
	ctx := context.Background()
	f := newObservedFixture(t, model.LevelViewFull)

	archivedItem := uuid.NewString()
	if err := f.tx.Exec(`INSERT INTO shared_items (id, patient_id, public_label, is_active, updated_at) VALUES (?, ?, 'Obat lama', false, now())`,
		archivedItem, f.patient).Error; err != nil {
		t.Fatalf("seed archived item: %v", err)
	}

	yesterdayNoon, _ := time.Parse("2006-01-02 15:04", f.yesterdayLocal+" 12:00")
	base := yesterdayNoon.Add(-localShift)

	seedLocalOcc(t, f.tx, f.patient, f.device, f.item, base, model.OutcomeTaken, model.DeliveryShown, true)
	// Obat arsip yang missed tidak boleh menurunkan adherence atau memutus streak.
	seedLocalOcc(t, f.tx, f.patient, f.device, archivedItem, base.Add(-time.Hour), model.OutcomeNone, model.DeliveryShown, true)

	got, err := f.svc.History(ctx, f.observer, f.patient, 7)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if got.Totals.Taken != 1 || got.Totals.Missed != 0 {
		t.Fatalf("obat arsip harus keluar dari Totals, dapat %+v", got.Totals)
	}
	if got.Adherence == nil || *got.Adherence != 1 || got.StreakDays != 1 {
		t.Fatalf("adherence mau 1 & streak 1, dapat adh=%v streak=%d", got.Adherence, got.StreakDays)
	}
	if len(got.Days[5].Items) != 1 || got.Days[5].Items[0].ItemID != f.item {
		t.Fatalf("rincian hari kemarin hanya boleh memuat obat aktif, dapat %+v", got.Days[5].Items)
	}
}
