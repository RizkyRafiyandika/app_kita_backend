package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/testdb"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOccurrenceRepository_UpsertIsIdempotent(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	deviceID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at) VALUES (?, ?, '1.0', true, now())`,
		deviceID, userID).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	repo := repository.NewOccurrenceRepository(tx)
	occID := uuid.NewString()
	itemID := uuid.NewString()
	dueAt := time.Now().Truncate(time.Second)

	occ := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 1,
	}

	// Kirim dua kali, persis skenario sync §14.9: "kirim dua kali = count tetap sama".
	if _, err := repo.Upsert(ctx, occ); err != nil {
		t.Fatalf("upsert pertama: %v", err)
	}
	if _, err := repo.Upsert(ctx, occ); err != nil {
		t.Fatalf("upsert kedua (sama persis): %v", err)
	}

	var count int64
	if err := tx.Model(&model.Occurrence{}).Where("patient_id = ? AND item_id = ? AND due_at = ?", userID, itemID, dueAt).
		Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("idempotensi gagal: dapat %d baris, mau 1", count)
	}
}

func TestOccurrenceRepository_UpsertRejectsStaleClientRev(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	deviceID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at) VALUES (?, ?, 'x', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at) VALUES (?, ?, '1.0', true, now())`,
		deviceID, userID).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	repo := repository.NewOccurrenceRepository(tx)
	occID := uuid.NewString()
	itemID := uuid.NewString()
	dueAt := time.Now().Truncate(time.Second)

	base := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 5, Outcome: model.OutcomeNone,
	}
	if _, err := repo.Upsert(ctx, base); err != nil {
		t.Fatalf("upsert awal (rev 5): %v", err)
	}

	// client_rev LEBIH KECIL (3 < 5) -- §14.9 "tolak baris dengan client_rev <= yang tersimpan".
	// Diterapkan: rejection sekarang bersyarat "lebih besar", baris dengan rev sama (<=) ditolak.
	stale := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 3, Outcome: model.OutcomeTaken,
	}
	accepted, err := repo.Upsert(ctx, stale)
	if err != nil {
		t.Fatalf("upsert stale (bukan error, cuma di-skip): %v", err)
	}
	if accepted {
		t.Fatal("upsert stale (rev 3 < 5) harus accepted=false")
	}

	got, err := repo.FindByID(ctx, occID)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.Outcome != model.OutcomeNone || got.ClientRev != 5 {
		t.Fatalf("baris basi (rev 3) tidak boleh menimpa -- dapat outcome=%s rev=%d, mau NONE/5",
			got.Outcome, got.ClientRev)
	}

	// client_rev LEBIH BESAR (9 > 5) -- harus diterima.
	newer := &model.Occurrence{
		ID: occID, PatientID: userID, ItemID: itemID, DueAt: dueAt,
		WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(dueAt),
		OriginDevice: deviceID, ClientRev: 9, Outcome: model.OutcomeTaken,
	}
	accepted2, err := repo.Upsert(ctx, newer)
	if err != nil {
		t.Fatalf("upsert newer: %v", err)
	}
	if !accepted2 {
		t.Fatal("upsert newer (rev 9 > 5) harus accepted=true")
	}
	got, err = repo.FindByID(ctx, occID)
	if err != nil {
		t.Fatalf("find setelah newer: %v", err)
	}
	if got.Outcome != model.OutcomeTaken || got.ClientRev != 9 {
		t.Fatalf("baris baru (rev 9) harus menang -- dapat outcome=%s rev=%d, mau TAKEN/9",
			got.Outcome, got.ClientRev)
	}
}

// TestOccurrenceRepository_ClaimOverdue adalah query inti sweeper (§12.5). Dari 6 baris, hanya 2
// yang BOLEH muncul -- membuktikan sekaligus: belum ditandai (NONE/SNOOZED), sudah lewat jendela,
// belum pernah ditimbang (swept_at), dan horizon_until Patient-nya cukup untuk disimpulkan (§9.4).
func TestOccurrenceRepository_ClaimOverdue(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	userID := uuid.NewString()
	deviceID := uuid.NewString()
	// last_sync_at = now(): HP sudah mengirim kabar sesudah semua jendela di bawah tutup, jadi
	// statusnya boleh disimpulkan (bukan NO_REPORT).
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at, horizon_until, last_sync_at) VALUES (?, ?, 'x', now(), now() + interval '7 days', now())`,
		userID, userID+"@test.local").Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at, capabilities) VALUES (?, ?, '1.0', true, now(), '{delivery_state}')`,
		deviceID, userID).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	// User kedua, horizon_until-nya BELUM nyampe due_at -- kasus "server belum tau jadwalnya".
	userNoHorizonID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO users (id, email, password_hash, created_at, horizon_until) VALUES (?, ?, 'x', now(), now() - interval '1 day')`,
		userNoHorizonID, userNoHorizonID+"@test.local").Error; err != nil {
		t.Fatalf("seed user tanpa horizon: %v", err)
	}
	deviceNoHorizonID := uuid.NewString()
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at) VALUES (?, ?, '1.0', true, now())`,
		deviceNoHorizonID, userNoHorizonID).Error; err != nil {
		t.Fatalf("seed device tanpa horizon: %v", err)
	}

	now := time.Now().Truncate(time.Second)
	newOcc := func(due time.Time, outcome, delivery, patientID, deviceID string) *model.Occurrence {
		return &model.Occurrence{
			ID: uuid.NewString(), PatientID: patientID, ItemID: uuid.NewString(),
			DueAt: due, WindowMin: 120, LocalLabel: "07:00", LocalDate: model.DateOnly(due),
			OriginDevice: deviceID, Outcome: outcome, DeliveryState: delivery,
		}
	}

	repo := repository.NewOccurrenceRepository(tx)

	overdueUnacted := newOcc(now.Add(-3*time.Hour), model.OutcomeNone, model.DeliveryUnknown, userID, deviceID)
	overdueSnoozed := newOcc(now.Add(-4*time.Hour), model.OutcomeSnoozed, model.DeliveryShown, userID, deviceID)
	overdueButTaken := newOcc(now.Add(-3*time.Hour), model.OutcomeTaken, model.DeliveryShown, userID, deviceID)
	notYetDue := newOcc(now.Add(1*time.Hour), model.OutcomeNone, model.DeliveryUnknown, userID, deviceID)
	alreadySwept := newOcc(now.Add(-5*time.Hour), model.OutcomeNone, model.DeliveryShown, userID, deviceID)
	alreadyNoReport := newOcc(now.Add(-6*time.Hour), model.OutcomeNone, model.DeliveryShown, userID, deviceID)
	overdueButNoHorizon := newOcc(now.Add(-3*time.Hour), model.OutcomeNone, model.DeliveryUnknown, userNoHorizonID, deviceNoHorizonID)

	for _, o := range []*model.Occurrence{overdueUnacted, overdueSnoozed, overdueButTaken, notYetDue, alreadySwept, alreadyNoReport, overdueButNoHorizon} {
		if _, err := repo.Upsert(ctx, o); err != nil {
			t.Fatalf("seed occurrence %s: %v", o.ID, err)
		}
	}
	if err := repo.MarkSwept(ctx, []string{alreadySwept.ID}, now); err != nil {
		t.Fatalf("MarkSwept: %v", err)
	}
	if err := repo.MarkNoReport(ctx, []string{alreadyNoReport.ID}, now); err != nil {
		t.Fatalf("MarkNoReport: %v", err)
	}

	got, err := repo.ClaimOverdue(ctx, now, 100)
	if err != nil {
		t.Fatalf("ClaimOverdue: %v", err)
	}

	byID := map[string]model.SweepCandidate{}
	for _, c := range got {
		byID[c.ID] = c
	}
	if len(got) != 2 {
		t.Fatalf("mau 2 hasil (overdueUnacted, overdueSnoozed), dapat %d: %+v", len(got), got)
	}
	if c := byID[overdueUnacted.ID]; c.Status != model.StatusUnreminded || !c.CanReport {
		t.Fatalf("overdueUnacted: mau UNREMINDED + can_report, dapat %+v", c)
	}
	if c := byID[overdueSnoozed.ID]; c.Status != model.StatusMissed {
		t.Fatalf("overdueSnoozed yang alarmnya tampil harus MISSED, dapat %+v", c)
	}
	// Urut due_at: yang paling lama jatuh tempo diproses duluan.
	if got[0].ID != overdueSnoozed.ID {
		t.Fatalf("urutan salah: %s duluan", got[0].ID)
	}

	// Yang sudah dikabarkan NO_REPORT tidak ikut ClaimOverdue, tapi menunggu di ClaimAwaitingReport.
	awaiting, err := repo.ClaimAwaitingReport(ctx, 100)
	if err != nil {
		t.Fatalf("ClaimAwaitingReport: %v", err)
	}
	if len(awaiting) != 1 || awaiting[0].ID != alreadyNoReport.ID || awaiting[0].Status != model.StatusMissed {
		t.Fatalf("awaiting mau [alreadyNoReport MISSED], dapat %+v", awaiting)
	}
}

func TestOccurrenceRepository_UpsertPersistsNotifyObserverFalse(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	patient := testdb.User(t, tx)
	device := testdb.Device(t, tx, patient, time.Now())
	repo := repository.NewOccurrenceRepository(tx)

	due := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	itemID := uuid.NewString()
	cancelledExistingID := uuid.NewString()

	// Simulasi slot awal (rev 1, notify_observer=true) lalu dibatalkan (rev 2, notify_observer=false).
	if _, err := repo.Upsert(ctx, &model.Occurrence{
		ID: cancelledExistingID, PatientID: patient, ItemID: itemID, DueAt: due,
		WindowMin: 120, LocalLabel: "18:00", LocalDate: model.DateOnly(due),
		DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone,
		NotifyObserver: true, OriginDevice: device, ClientRev: 1,
	}); err != nil {
		t.Fatalf("seed awal: %v", err)
	}

	accepted, err := repo.Upsert(ctx, &model.Occurrence{
		ID: cancelledExistingID, PatientID: patient, ItemID: itemID, DueAt: due,
		WindowMin: 120, LocalLabel: "18:00", LocalDate: model.DateOnly(due),
		DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone,
		NotifyObserver: false, OriginDevice: device, ClientRev: 2,
	})
	if err != nil || !accepted {
		t.Fatalf("upsert pembatalan (rev 2, notify_observer=false): accepted=%v err=%v", accepted, err)
	}

	// Baris baru langsung notify_observer=false juga tidak boleh jatuh ke DEFAULT true.
	directFalseID := uuid.NewString()
	if _, err := repo.Upsert(ctx, &model.Occurrence{
		ID: directFalseID, PatientID: patient, ItemID: itemID, DueAt: due.Add(24 * time.Hour),
		WindowMin: 120, LocalLabel: "18:00", LocalDate: model.DateOnly(due.Add(24 * time.Hour)),
		DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone,
		NotifyObserver: false, OriginDevice: device, ClientRev: 2,
	}); err != nil {
		t.Fatalf("insert langsung notify_observer=false: %v", err)
	}

	for _, id := range []string{cancelledExistingID, directFalseID} {
		got, err := repo.FindByID(ctx, id)
		if err != nil {
			t.Fatalf("find %s: %v", id, err)
		}
		if got.NotifyObserver {
			t.Fatalf("occurrence %s harus notify_observer=false, dapat true", id)
		}
	}

	visible, err := repo.FindForObserver(ctx, patient, due.Format("2006-01-02"), due.Add(24*time.Hour).Format("2006-01-02"))
	if err != nil {
		t.Fatalf("FindForObserver: %v", err)
	}
	if len(visible) != 0 {
		t.Fatalf("dosis yang dibatalkan tidak boleh tampil di layar Observer, dapat %+v", visible)
	}
}
