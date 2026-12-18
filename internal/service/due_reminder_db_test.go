package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"app-kita/internal/scheduler"
	"app-kita/internal/service"
	"app-kita/internal/testdb"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDueReminders_UrgencyCapsSnoozeDismissAndPrivacy(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	patient := testdb.User(t, tx)
	obsBasic := testdb.User(t, tx)
	obsFull := testdb.User(t, tx)
	patientDev := testdb.Device(t, tx, patient, now)
	testdb.Link(t, tx, patient, obsBasic, model.LinkActive, model.LevelViewBasic)
	testdb.Link(t, tx, patient, obsFull, model.LinkActive, model.LevelViewFull)

	linkRepo := repository.NewFamilyLinkRepository(tx)
	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), linkRepo)
	sw := scheduler.NewSweeper(tx)

	horizon := now.Add(7 * 24 * time.Hour)
	prioNormal := model.PriorityNormal
	prioImp := model.PriorityImportant
	prioUrg := model.PriorityUrgent
	pubNormal := "Obat Tensi"
	pubImp := "Obat Gula"
	kv := 1
	cipher := []byte("ciphertext-obat-rahasia")

	itemNormal := uuid.NewString()
	itemImp := uuid.NewString()
	itemUrg := uuid.NewString()
	occNormal := uuid.NewString()
	occImp := uuid.NewString()
	occUrg := uuid.NewString()

	// 1. Sync awal: 3 obat + 3 occurrence SHOWN pada due_at berbeda di hari yang sama.
	due1 := now.Add(-2 * time.Minute)
	due2 := now.Add(-1 * time.Minute)
	due3 := now
	fired := now
	_, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: horizon,
		Items: []model.SharedItem{
			{ID: itemNormal, PublicLabel: &pubNormal, IsActive: true, Priority: &prioNormal, KeyVersion: &kv, EncryptedPayload: cipher},
			{ID: itemImp, PublicLabel: &pubImp, IsActive: true, Priority: &prioImp},
			{ID: itemUrg, IsActive: true, Priority: &prioUrg},
		},
		Occurrences: []model.Occurrence{
			{
				ID: occNormal, ItemID: itemNormal, DueAt: due1, WindowMin: 120,
				LocalLabel: "08:00", LocalDate: model.DateOnly(now),
				DeliveryState: model.DeliveryShown, FiredAt: &fired,
				Outcome: model.OutcomeNone, NotifyObserver: true, ClientRev: 1,
			},
			{
				ID: occImp, ItemID: itemImp, DueAt: due2, WindowMin: 120,
				LocalLabel: "08:01", LocalDate: model.DateOnly(now),
				DeliveryState: model.DeliveryShown, FiredAt: &fired,
				Outcome: model.OutcomeNone, NotifyObserver: true, ClientRev: 1,
			},
			{
				ID: occUrg, ItemID: itemUrg, DueAt: due3, WindowMin: 120,
				LocalLabel: "08:02", LocalDate: model.DateOnly(now),
				DeliveryState: model.DeliveryShown, FiredAt: &fired,
				Outcome: model.OutcomeNone, NotifyObserver: true, ClientRev: 1,
			},
		},
	})
	if err != nil {
		t.Fatalf("sync awal: %v", err)
	}

	var rows []model.NotificationOutbox
	if err := tx.Where("payload->'data'->>'type' = ?", model.NotifDoseDue).Order("created_at, dedupe_key").Find(&rows).Error; err != nil {
		t.Fatalf("baca outbox: %v", err)
	}
	// 3 occurrence × 2 observer = 6 dose_due instan saat sync SHOWN.
	if len(rows) != 6 {
		t.Fatalf("mau 6 dose_due instan, dapat %d", len(rows))
	}

	// Cek privasi VIEW_BASIC vs VIEW_FULL untuk occNormal (slot 1/3 Pagi).
	var basicRow, fullRow *model.NotificationOutbox
	for i := range rows {
		r := &rows[i]
		if r.Payload.Data[notifier.DataKeyOccurrenceID] != occNormal {
			continue
		}
		if r.TargetUserID == obsBasic {
			basicRow = r
		} else if r.TargetUserID == obsFull {
			fullRow = r
		}
	}
	if basicRow == nil || fullRow == nil {
		t.Fatalf("row basic/full untuk occNormal tidak lengkap")
	}
	if basicRow.Payload.Data["item_id"] != "" || basicRow.Payload.Data["encrypted_payload"] != "" {
		t.Fatalf("VIEW_BASIC tidak boleh menerima item_id/encrypted_payload: %+v", basicRow.Payload.Data)
	}
	if basicRow.Payload.Data["fallback_label"] != "Obat 1 (Pagi)" {
		t.Fatalf("VIEW_BASIC fallback_label=%q, mau Obat 1 (Pagi)", basicRow.Payload.Data["fallback_label"])
	}
	if fullRow.Payload.Data["item_id"] != itemNormal ||
		fullRow.Payload.Data["encrypted_payload"] != base64.StdEncoding.EncodeToString(cipher) ||
		fullRow.Payload.Data["fallback_label"] != pubNormal {
		t.Fatalf("VIEW_FULL harus menerima metadata E2EE & public_label: %+v", fullRow.Payload.Data)
	}

	// 2. Patient menunda occImp sampai +12 menit -> kirim dose_dismiss (snoozed), tunda pengulangan.
	snoozeUntil := now.Add(12 * time.Minute)
	acted := now.Add(time.Minute)
	_, err = syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: horizon,
		Occurrences: []model.Occurrence{{
			ID: occImp, ItemID: itemImp, DueAt: due2, WindowMin: 120,
			LocalLabel: "08:01", LocalDate: model.DateOnly(now),
			DeliveryState: model.DeliveryShown, FiredAt: &fired,
			Outcome: model.OutcomeSnoozed, ActedAt: &acted, SnoozedUntil: &snoozeUntil,
			NotifyObserver: true, ClientRev: 2,
		}},
	})
	if err != nil {
		t.Fatalf("sync snooze: %v", err)
	}
	var dismissCount int64
	tx.Model(&model.NotificationOutbox{}).
		Where("payload->'data'->>'type' = ? AND payload->'data'->>'occurrence_id' = ? AND payload->'data'->>'reason' = 'snoozed'",
			model.NotifDoseDismiss, occImp).
		Count(&dismissCount)
	if dismissCount != 2 {
		t.Fatalf("snooze harus mengirim 2 dose_dismiss (per observer), dapat %d", dismissCount)
	}

	// 3. Jalankan Sweeper di +10 menit:
	//    - occNormal tidak boleh terulang (tetap 1).
	//    - occImp belum boleh terulang karena ditunda sampai +12 menit.
	//    - occUrg terulang (+5m sudah lewat -> count jadi 2).
	countDue := func(occID string) int {
		var c int
		tx.Raw("SELECT observer_remind_count FROM occurrences WHERE id = ?", occID).Scan(&c)
		return c
	}
	sw.SetNow(func() time.Time { return now.Add(10 * time.Minute) })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("sweeper +10m: %v", err)
	}
	if countDue(occNormal) != 1 || countDue(occImp) != 1 || countDue(occUrg) != 2 {
		t.Fatalf("di +10m mau normal=1 imp=1 urg=2, dapat normal=%d imp=%d urg=%d",
			countDue(occNormal), countDue(occImp), countDue(occUrg))
	}

	// 4. Jalankan Sweeper di +13 menit: occImp sekarang terulang (count=2).
	sw.SetNow(func() time.Time { return now.Add(13 * time.Minute) })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("sweeper +13m: %v", err)
	}
	if countDue(occImp) != 2 {
		t.Fatalf("di +13m mau imp=2 setelah snooze berakhir, dapat %d", countDue(occImp))
	}

	// 5. Patient menandai occNormal & occImp? Tandai occImp TAKEN setelah batas cap dicek dulu:
	//    Simulasi tick tiap 5 menit sampai +100 menit -> occImp berhenti di 6, occUrg berhenti di 12.
	for min := 15; min <= 105; min += 5 {
		ts := now.Add(time.Duration(min) * time.Minute)
		sw.SetNow(func() time.Time { return ts })
		if _, err := sw.Tick(ctx); err != nil {
			t.Fatalf("sweeper +%dm: %v", min, err)
		}
	}
	if countDue(occNormal) != 1 {
		t.Fatalf("NORMAL harus berhenti di 1, dapat %d", countDue(occNormal))
	}
	if countDue(occImp) != 6 {
		t.Fatalf("IMPORTANT harus berhenti di maks 6, dapat %d", countDue(occImp))
	}
	if countDue(occUrg) != 12 {
		t.Fatalf("URGENT harus berhenti di maks 12, dapat %d", countDue(occUrg))
	}

	// 6. Patient menandai occUrg TAKEN -> kirim dose_dismiss (taken).
	takenAt := now.Add(106 * time.Minute)
	_, err = syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: horizon,
		Occurrences: []model.Occurrence{{
			ID: occUrg, ItemID: itemUrg, DueAt: due3, WindowMin: 120,
			LocalLabel: "08:02", LocalDate: model.DateOnly(now),
			DeliveryState: model.DeliveryShown, FiredAt: &fired,
			Outcome: model.OutcomeTaken, ActedAt: &takenAt,
			NotifyObserver: true, ClientRev: 2,
		}},
	})
	if err != nil {
		t.Fatalf("sync taken: %v", err)
	}
	var takenDismiss int64
	tx.Model(&model.NotificationOutbox{}).
		Where("payload->'data'->>'type' = ? AND payload->'data'->>'occurrence_id' = ? AND payload->'data'->>'reason' = 'taken'",
			model.NotifDoseDismiss, occUrg).
		Count(&takenDismiss)
	if takenDismiss != 2 {
		t.Fatalf("TAKEN harus mengirim 2 dose_dismiss, dapat %d", takenDismiss)
	}
}

func TestDueReminders_OfflineWordingMuteAndAutoResetOnSync(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	staleSync := now.Add(-time.Hour)

	patient := testdb.User(t, tx)
	obs1 := testdb.User(t, tx)
	obs2 := testdb.User(t, tx)
	patientDev := testdb.Device(t, tx, patient, staleSync)
	testdb.Link(t, tx, patient, obs1, model.LinkActive, model.LevelViewFull)
	testdb.Link(t, tx, patient, obs2, model.LinkActive, model.LevelViewBasic)

	linkRepo := repository.NewFamilyLinkRepository(tx)
	occRepo := repository.NewOccurrenceRepository(tx)
	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), linkRepo)
	obsSvc := service.NewObservedService(linkRepo, occRepo, repository.NewUserRepository(tx), repository.NewDeviceRepository(tx))
	sw := scheduler.NewSweeper(tx)

	horizon := now.Add(7 * 24 * time.Hour)
	prioImp := model.PriorityImportant
	itemImp := uuid.NewString()
	occImp := uuid.NewString()

	// 1. Seed jadwal IMPORTANT (DeliveryUnknown agar tidak langsung kirim dose_due saat sync),
	//    lalu mundurkan last_sync_at menjadi 1 jam lalu untuk mensimulasikan HP Patient offline.
	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: horizon,
		Items:        []model.SharedItem{{ID: itemImp, IsActive: true, Priority: &prioImp}},
		Occurrences: []model.Occurrence{{
			ID: occImp, ItemID: itemImp, DueAt: now, WindowMin: 120,
			LocalLabel: "08:00", LocalDate: model.DateOnly(now),
			DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone,
			NotifyObserver: true, ClientRev: 1,
		}},
	}); err != nil {
		t.Fatalf("seed sync: %v", err)
	}
	if err := tx.Model(&model.User{}).Where("id = ?", patient).Update("last_sync_at", staleSync).Error; err != nil {
		t.Fatalf("set stale last_sync_at: %v", err)
	}

	// 2. Tick awal pada jam obat: kedua observer menerima dose_due ke-1 dengan wording offline.
	sw.SetNow(func() time.Time { return now })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("sweeper t=0: %v", err)
	}
	var firstRows []model.NotificationOutbox
	if err := tx.Where("target_user_id IN ? AND payload->'data'->>'type' = ? AND payload->'data'->>'occurrence_id' = ?",
		[]string{obs1, obs2}, model.NotifDoseDue, occImp).Order("dedupe_key").Find(&firstRows).Error; err != nil {
		t.Fatalf("baca dose_due ke-1: %v", err)
	}
	if len(firstRows) != 2 {
		t.Fatalf("mau 2 dose_due offline ke-1, dapat %d", len(firstRows))
	}
	for _, r := range firstRows {
		if r.Payload.Data["patient_offline"] != "1" {
			t.Fatalf("target %s: patient_offline=%q, mau 1", r.TargetUserID, r.Payload.Data["patient_offline"])
		}
		if r.Payload.Data["last_sync_at"] != staleSync.UTC().Format(time.RFC3339) {
			t.Fatalf("target %s: last_sync_at=%q, mau %q", r.TargetUserID, r.Payload.Data["last_sync_at"], staleSync.UTC().Format(time.RFC3339))
		}
		if !strings.Contains(r.Payload.Body, "belum mengirim kabar") {
			t.Fatalf("target %s: body harus pakai wording offline, dapat %q", r.TargetUserID, r.Payload.Body)
		}
		if r.Payload.Data[notifier.DataKeyDialogTone] != "warning" {
			t.Fatalf("target %s: IMPORTANT offline dialog_tone=%q, mau warning", r.TargetUserID, r.Payload.Data[notifier.DataKeyDialogTone])
		}
	}

	// 3. obs1 membisukan pengulangan saat offline; Today() memantulkan status per observer.
	muted, err := obsSvc.SetOfflineMute(ctx, obs1, patient, true)
	if err != nil || !muted {
		t.Fatalf("SetOfflineMute(true): muted=%v err=%v", muted, err)
	}
	t1, err := obsSvc.Today(ctx, obs1, patient, "")
	if err != nil || !t1.MutedWhileOffline {
		t.Fatalf("obs1 Today MutedWhileOffline=%v err=%v, mau true", t1 != nil && t1.MutedWhileOffline, err)
	}
	t2, err := obsSvc.Today(ctx, obs2, patient, "")
	if err != nil || t2.MutedWhileOffline {
		t.Fatalf("obs2 Today MutedWhileOffline=%v err=%v, mau false", t2 != nil && t2.MutedWhileOffline, err)
	}

	// 4. Tick di +10m: obs1 dilewati (tetap 1), obs2 tetap menerima pengulangan ke-2 (total 2).
	countFor := func(userID, notifType string) int64 {
		var n int64
		tx.Model(&model.NotificationOutbox{}).
			Where("target_user_id = ? AND payload->'data'->>'type' = ?", userID, notifType).
			Count(&n)
		return n
	}
	sw.SetNow(func() time.Time { return now.Add(10 * time.Minute) })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("sweeper +10m: %v", err)
	}
	if countFor(obs1, model.NotifDoseDue) != 1 || countFor(obs2, model.NotifDoseDue) != 2 {
		t.Fatalf("di +10m mau obs1=1 obs2=2, dapat obs1=%d obs2=%d",
			countFor(obs1, model.NotifDoseDue), countFor(obs2, model.NotifDoseDue))
	}

	// 5. Patient mengirim heartbeat sync kosong: mute obs1 otomatis reset ke false + obs1 terima observed_sync.
	syncBefore := countFor(obs1, "observed_sync")
	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{HorizonUntil: horizon}); err != nil {
		t.Fatalf("heartbeat sync: %v", err)
	}
	t1After, err := obsSvc.Today(ctx, obs1, patient, "")
	if err != nil || t1After.MutedWhileOffline {
		t.Fatalf("obs1 harus otomatis unmute setelah heartbeat sync, muted=%v err=%v",
			t1After != nil && t1After.MutedWhileOffline, err)
	}
	if countFor(obs1, "observed_sync") <= syncBefore {
		t.Fatalf("obs1 harus menerima observed_sync senyap saat mute offline di-reset")
	}

	// 6. Tick di +20m: obs1 kembali menerima pengulangan (ke-3) dengan wording online (patient_offline kosong).
	sw.SetNow(func() time.Time { return now.Add(20 * time.Minute) })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("sweeper +20m: %v", err)
	}
	var latestObs1 model.NotificationOutbox
	if err := tx.Where("target_user_id = ? AND payload->'data'->>'type' = ? AND payload->'data'->>'occurrence_id' = ?",
		obs1, model.NotifDoseDue, occImp).Order("created_at DESC, dedupe_key DESC").First(&latestObs1).Error; err != nil {
		t.Fatalf("baca dose_due terbaru obs1: %v", err)
	}
	if countFor(obs1, model.NotifDoseDue) != 2 {
		t.Fatalf("di +20m obs1 harus menerima dose_due baru (total 2), dapat %d", countFor(obs1, model.NotifDoseDue))
	}
	if latestObs1.Payload.Data["patient_offline"] != "" {
		t.Fatalf("setelah online patient_offline harus kosong, dapat %q", latestObs1.Payload.Data["patient_offline"])
	}
	if strings.Contains(latestObs1.Payload.Body, "belum mengirim kabar") {
		t.Fatalf("setelah online body harus memakai wording online, dapat %q", latestObs1.Payload.Body)
	}
}
