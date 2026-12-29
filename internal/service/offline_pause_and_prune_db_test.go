package service_test

import (
	"app-kita/internal/authn"
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/scheduler"
	"app-kita/internal/service"
	"app-kita/internal/testdb"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSync_PrunesOrphanControlVisitsAndDismissesActiveDose(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	patient := testdb.User(t, tx)
	obs := testdb.User(t, tx)
	patientDev := testdb.Device(t, tx, patient, now)
	testdb.Link(t, tx, patient, obs, model.LinkActive, model.LevelViewFull)

	itemID := uuid.NewString()
	occID := uuid.NewString()
	ctrlID := uuid.NewString()

	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), repository.NewFamilyLinkRepository(tx))
	obsSvc := service.NewObservedServiceFull(
		repository.NewFamilyLinkRepository(tx),
		repository.NewOccurrenceRepository(tx),
		repository.NewUserRepository(tx),
		repository.NewDeviceRepository(tx),
		nil,
		repository.NewControlVisitRepository(tx),
	)

	horizon := now.Add(7 * 24 * time.Hour)
	prio := model.PriorityUrgent
	label := "Kontrol Jantung"
	schedAt := now.Add(24 * time.Hour)

	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: horizon,
		Items:        []model.SharedItem{{ID: itemID, IsActive: true, Priority: &prio}},
		Occurrences: []model.Occurrence{{
			ID: occID, ItemID: itemID, DueAt: now.Add(-10 * time.Second), WindowMin: 120,
			LocalLabel: "08:00", LocalDate: model.DateOnly(now),
			DeliveryState: model.DeliveryShown, Outcome: model.OutcomeNone,
			NotifyObserver: true, ClientRev: 1,
		}},
		ControlVisits: []model.ControlVisit{{
			ID: ctrlID, PublicLabel: &label, Status: model.ControlScheduled,
			ScheduledAt: &schedAt, NotifyObserver: true, ClientRev: 1,
		}},
	}); err != nil {
		t.Fatalf("seed sync: %v", err)
	}

	// Simulasikan HP baru kosong mengirim active_item_ids=[] dan active_control_visit_ids=[].
	emptyItems := []string{}
	emptyCtrls := []string{}
	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil:          horizon,
		ActiveItemIDs:         &emptyItems,
		ActiveControlVisitIDs: &emptyCtrls,
	}); err != nil {
		t.Fatalf("empty prune sync: %v", err)
	}

	// Jadwal kontrol lama dan dosis aktif obat orphan tidak boleh muncul lagi di layar Observer.
	today, err := obsSvc.Today(ctx, obs, patient, "")
	if err != nil {
		t.Fatalf("Today: %v", err)
	}
	if len(today.ControlVisits) != 0 {
		t.Fatalf("jadwal kontrol orphan harus hilang dari Observer, dapat %d", len(today.ControlVisits))
	}
	if len(today.Items) != 0 {
		t.Fatalf("dosis aktif dari obat orphan harus hilang dari Observer, dapat %d", len(today.Items))
	}

	// Karena dosis tadi sudah sempat mengirim dose_due (remind_count=1), prune harus mengirim dose_dismiss.
	var dismissCount int64
	if err := tx.Model(&model.NotificationOutbox{}).
		Where("target_user_id = ? AND payload->'data'->>'type' = ? AND payload->'data'->>'occurrence_id' = ?",
			obs, model.NotifDoseDismiss, occID).
		Count(&dismissCount).Error; err != nil {
		t.Fatalf("hitung dose_dismiss: %v", err)
	}
	if dismissCount != 1 {
		t.Fatalf("mau 1 dose_dismiss untuk obat orphan aktif, dapat %d", dismissCount)
	}
}

func TestTransferWithoutPackage_PrunesPlansAndNotifiesObserver(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	patient := testdb.User(t, tx)
	obs := testdb.User(t, tx)
	oldDev := testdb.Device(t, tx, patient, now)
	newDev := uuid.NewString()
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at, device_name, capabilities)
		VALUES (?, ?, '1.0', false, ?, 'HP Baru', ARRAY['delivery_state'])`, newDev, patient, now).Error; err != nil {
		t.Fatalf("insert new device: %v", err)
	}
	testdb.Link(t, tx, patient, obs, model.LinkActive, model.LevelViewFull)

	itemID := uuid.NewString()
	ctrlID := uuid.NewString()

	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), repository.NewFamilyLinkRepository(tx))
	horizon := now.Add(7 * 24 * time.Hour)
	schedAt := now.Add(48 * time.Hour)
	if _, err := syncSvc.Sync(ctx, patient, oldDev, model.SyncRequest{
		HorizonUntil: horizon,
		Items:        []model.SharedItem{{ID: itemID, IsActive: true}},
		ControlVisits: []model.ControlVisit{{
			ID: ctrlID, Status: model.ControlScheduled, ScheduledAt: &schedAt, NotifyObserver: true, ClientRev: 1,
		}},
	}); err != nil {
		t.Fatalf("seed old device sync: %v", err)
	}

	// Minta transfer dari HP baru, lalu auto-approve lewat 24 jam tanpa paket data.
	clock := now
	transferSvc := service.NewDeviceTransferService(repository.NewAuthRepository(tx), service.DeviceTransferConfig{
		AutoApproveAfter: 24 * time.Hour,
		Now:              func() time.Time { return clock },
	})
	view, _, err := transferSvc.Request(ctx, authn.Principal{UserID: patient, DeviceID: newDev}, "")
	if err != nil {
		t.Fatalf("Request transfer: %v", err)
	}
	clock = now.Add(25 * time.Hour)
	done, err := transferSvc.AutoApproveDue(ctx)
	if err != nil || done != 1 {
		t.Fatalf("AutoApproveDue: done=%d err=%v (transfer=%s)", done, err, view.ID)
	}

	// Obat & kontrol lama harus sudah dinonaktifkan otomatis.
	var activeItems, activeControls int64
	tx.Model(&model.SharedItem{}).Where("id = ? AND is_active = true", itemID).Count(&activeItems)
	tx.Model(&model.ControlVisit{}).Where("id = ? AND deleted_at IS NULL", ctrlID).Count(&activeControls)
	if activeItems != 0 || activeControls != 0 {
		t.Fatalf("transfer tanpa paket harus membersihkan rencana lama: activeItems=%d activeControls=%d", activeItems, activeControls)
	}

	// Observer menerima 1 notifikasi tenang `device_transferred_empty`.
	var notifCount int64
	tx.Model(&model.NotificationOutbox{}).
		Where("target_user_id = ? AND payload->'data'->>'type' = ?", obs, model.NotifDeviceTransferredEmpty).
		Count(&notifCount)
	if notifCount != 1 {
		t.Fatalf("observer harus menerima 1 notif device_transferred_empty, dapat %d", notifCount)
	}
}

func TestSweeper_LongOfflineSuppressesSpamAndSuggestsPause(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	longAgo := now.Add(-26 * time.Hour)

	patient := testdb.User(t, tx)
	obs := testdb.User(t, tx)
	patientDev := testdb.Device(t, tx, patient, longAgo)
	testdb.Link(t, tx, patient, obs, model.LinkActive, model.LevelViewFull)

	itemID := uuid.NewString()
	occID := uuid.NewString()

	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), repository.NewFamilyLinkRepository(tx))
	prio := model.PriorityImportant
	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: now.Add(7 * 24 * time.Hour),
		Items:        []model.SharedItem{{ID: itemID, IsActive: true, Priority: &prio}},
		Occurrences: []model.Occurrence{{
			ID: occID, ItemID: itemID, DueAt: now, WindowMin: 60,
			LocalLabel: "08:00", LocalDate: model.DateOnly(now),
			DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone,
			NotifyObserver: true, ClientRev: 1,
		}},
	}); err != nil {
		t.Fatalf("seed sync: %v", err)
	}
	// Mundurkan last_sync_at & last_seen_at ke 26 jam lalu (> 24 jam LongOfflineSuppressAfter).
	tx.Model(&model.User{}).Where("id = ?", patient).Update("last_sync_at", longAgo)
	tx.Model(&model.Device{}).Where("id = ?", patientDev).Update("last_seen_at", longAgo)

	sw := scheduler.NewSweeper(tx)
	sw.SetNow(func() time.Time { return now })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("sweeper tick: %v", err)
	}

	// Tidak boleh ada spam dose_due saat HP mati >= 24 jam.
	var dueCount int64
	tx.Model(&model.NotificationOutbox{}).
		Where("target_user_id = ? AND payload->'data'->>'type' = ?", obs, model.NotifDoseDue).
		Count(&dueCount)
	if dueCount != 0 {
		t.Fatalf("HP mati >= 24 jam tidak boleh mengirim spam dose_due, dapat %d", dueCount)
	}

	// CONTACT_LOST harus menyertakan suggest_pause="1" dan pause_action_label.
	var lost model.NotificationOutbox
	if err := tx.Where("target_user_id = ? AND payload->'data'->>'type' = ?", obs, model.ContactLost).First(&lost).Error; err != nil {
		t.Fatalf("CONTACT_LOST tidak ditemukan: %v", err)
	}
	if lost.Payload.Data["suggest_pause"] != "1" || lost.Payload.Data["pause_action_label"] == "" {
		t.Fatalf("CONTACT_LOST >= 24 jam harus membawa suggest_pause=1, dapat %+v", lost.Payload.Data)
	}

	// Setelah Observer mengaktifkan "Jeda sampai aktif" (muted_while_offline=true),
	// hari berikutnya CONTACT_LOST juga tidak boleh masuk lagi.
	obsSvc := service.NewObservedServiceFull(
		repository.NewFamilyLinkRepository(tx),
		repository.NewOccurrenceRepository(tx),
		repository.NewUserRepository(tx),
		repository.NewDeviceRepository(tx),
		nil,
		repository.NewControlVisitRepository(tx),
	)
	if _, err := obsSvc.SetOfflineMute(ctx, obs, patient, true); err != nil {
		t.Fatalf("SetOfflineMute: %v", err)
	}
	sw.SetNow(func() time.Time { return now.Add(24 * time.Hour) })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("sweeper day+1: %v", err)
	}
	var lostCount int64
	tx.Model(&model.NotificationOutbox{}).
		Where("target_user_id = ? AND payload->'data'->>'type' = ?", obs, model.ContactLost).
		Count(&lostCount)
	if lostCount != 1 {
		t.Fatalf("setelah Jeda sampai aktif, CONTACT_LOST hari berikutnya harus diam (tetap 1), dapat %d", lostCount)
	}
}

func TestSync_PrunesAlreadySweptUnreportedGhostWhilePreservingRealHistory(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	patient := testdb.User(t, tx)
	obs := testdb.User(t, tx)
	patientDev := testdb.Device(t, tx, patient, now)
	testdb.Link(t, tx, patient, obs, model.LinkActive, model.LevelViewFull)

	itemID := uuid.NewString()
	ghostSweptID := uuid.NewString()
	realTakenID := uuid.NewString()
	realMissedID := uuid.NewString()

	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), repository.NewFamilyLinkRepository(tx))
	obsSvc := service.NewObservedServiceFull(
		repository.NewFamilyLinkRepository(tx),
		repository.NewOccurrenceRepository(tx),
		repository.NewUserRepository(tx),
		repository.NewDeviceRepository(tx),
		nil,
		repository.NewControlVisitRepository(tx),
	)

	today := model.DateOnly(now)
	takenAt := now.Add(-4 * time.Hour)
	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: now.Add(7 * 24 * time.Hour),
		Items:        []model.SharedItem{{ID: itemID, IsActive: true}},
		Occurrences: []model.Occurrence{
			{
				// Kasus nyata ayahwawan 10:30: sudah disapu sweeper (swept_at terisi) saat HP lama offline,
				// delivery_state masih UNKNOWN & outcome NONE -> murni jadwal hantu!
				ID: ghostSweptID, ItemID: itemID, DueAt: now.Add(-3 * time.Hour), WindowMin: 120,
				LocalLabel: "10:30", LocalDate: today,
				DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone,
				NotifyObserver: true, ClientRev: 1,
			},
			{
				// Riwayat nyata: benar-benar diminum -> wajib tetap terjaga.
				ID: realTakenID, ItemID: itemID, DueAt: now.Add(-4 * time.Hour), WindowMin: 120,
				LocalLabel: "07:00", LocalDate: today,
				DeliveryState: model.DeliveryShown, Outcome: model.OutcomeTaken, ActedAt: &takenAt,
				NotifyObserver: true, ClientRev: 1,
			},
			{
				// Riwayat nyata: alarm benar-benar berbunyi (SHOWN) lalu terlewat & sudah disapu -> wajib tetap terjaga.
				ID: realMissedID, ItemID: itemID, DueAt: now.Add(-5 * time.Hour), WindowMin: 60,
				LocalLabel: "06:00", LocalDate: today,
				DeliveryState: model.DeliveryShown, Outcome: model.OutcomeNone,
				NotifyObserver: true, ClientRev: 1,
			},
		},
	}); err != nil {
		t.Fatalf("seed sync: %v", err)
	}

	sweptAt := now.Add(-45 * time.Minute)
	if err := tx.Model(&model.Occurrence{}).
		Where("id IN ?", []string{ghostSweptID, realMissedID}).
		Update("swept_at", sweptAt).Error; err != nil {
		t.Fatalf("mark swept_at: %v", err)
	}

	// HP baru kosong sync active_item_ids=[].
	emptyItems := []string{}
	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil:  now.Add(7 * 24 * time.Hour),
		ActiveItemIDs: &emptyItems,
	}); err != nil {
		t.Fatalf("empty prune sync: %v", err)
	}

	got, err := obsSvc.Today(ctx, obs, patient, now.Format("2006-01-02"))
	if err != nil {
		t.Fatalf("Today: %v", err)
	}
	seen := map[string]bool{}
	for _, it := range got.Items {
		seen[it.OccurrenceID] = true
	}
	if seen[ghostSweptID] {
		t.Fatalf("jadwal hantu 10:30 (swept + UNKNOWN + NONE) harus hilang dari layar Observer")
	}
	if !seen[realTakenID] {
		t.Fatalf("riwayat nyata TAKEN harus tetap tampil di layar Observer")
	}
	if !seen[realMissedID] {
		t.Fatalf("riwayat nyata MISSED (SHOWN + swept) harus tetap tampil di layar Observer")
	}
}
