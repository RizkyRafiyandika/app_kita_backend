package service_test

import (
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

func strPtrTest(s string) *string { return &s }

func TestControlVisits_SyncObserverReBACAndSweeper(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()

	patient := testdb.User(t, tx)
	observer := testdb.User(t, tx)
	device := testdb.Device(t, tx, patient, time.Now().UTC())
	linkID := testdb.Link(t, tx, patient, observer, model.LinkActive, model.LevelViewBasic)

	now := time.Now().UTC().Truncate(time.Second)
	ticketAt := now.Add(10 * time.Minute)
	ctrlID := uuid.Must(uuid.NewV7()).String()

	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), repository.NewFamilyLinkRepository(tx))
	res, err := syncSvc.Sync(ctx, patient, device, model.SyncRequest{
		HorizonUntil: now.Add(14 * 24 * time.Hour),
		ControlVisits: []model.ControlVisit{
			{
				ID:              ctrlID,
				PublicLabel:     strPtrTest("Kontrol rutin"),
				Status:          model.ControlWaitingTicket,
				TargetDate:      strPtrTest(now.AddDate(0, 0, 7).Format("2006-01-02")),
				TicketOpenAt:    &ticketAt,
				TicketOpenLabel: strPtrTest("06:55"),
				NotifyObserver:  true,
				NeedHelpBooking: true,
				ClientRev:       1,
			},
		},
	})
	if err != nil || res.Accepted != 1 {
		t.Fatalf("sync control visit pertama gagal: %+v err=%v", res, err)
	}

	// Revisi sama/lebih kecil harus ditolak (idempoten).
	resDup, err := syncSvc.Sync(ctx, patient, device, model.SyncRequest{
		HorizonUntil: now.Add(14 * 24 * time.Hour),
		ControlVisits: []model.ControlVisit{
			{ID: ctrlID, Status: model.ControlWaitingTicket, NotifyObserver: true, ClientRev: 1},
		},
	})
	if err != nil || resDup.Accepted != 0 || len(resDup.Rejected) != 1 {
		t.Fatalf("revisi sama harus ditolak: %+v err=%v", resDup, err)
	}

	// VIEW_BASIC: melihat jadwal kontrol, tapi public_label disembunyikan (nil).
	obsSvc := service.NewObservedServiceFull(
		repository.NewFamilyLinkRepository(tx),
		repository.NewOccurrenceRepository(tx),
		repository.NewUserRepository(tx),
		repository.NewDeviceRepository(tx),
		repository.NewManageRepository(tx),
		repository.NewControlVisitRepository(tx),
	)
	basicToday, err := obsSvc.Today(ctx, observer, patient, "")
	if err != nil || len(basicToday.ControlVisits) != 1 {
		t.Fatalf("VIEW_BASIC Today harus memuat 1 control visit: %+v err=%v", basicToday, err)
	}
	if basicToday.ControlVisits[0].PublicLabel != nil || !basicToday.ControlVisits[0].NeedHelpBooking {
		t.Fatalf("VIEW_BASIC harus menyembunyikan public_label & meneruskan need_help_booking: %+v", basicToday.ControlVisits[0])
	}

	// Upgrade ke VIEW_FULL -> public_label terlihat, dan overview menandai need_check_count = 1.
	tx.Exec(`UPDATE family_links SET permission_level = 'VIEW_FULL' WHERE id = ?`, linkID)
	ov, err := obsSvc.Overview(ctx, observer)
	if err != nil || ov.Summary.NeedCheckCount != 1 {
		t.Fatalf("Overview mau need_check_count=1 saat need_help_booking aktif: %+v err=%v", ov, err)
	}
	gotVisit := ov.ObservedToday[patient].ControlVisits[0]
	if gotVisit.PublicLabel == nil || *gotVisit.PublicLabel != "Kontrol rutin" {
		t.Fatalf("VIEW_FULL harus melihat public_label: %+v", gotVisit)
	}

	// Sweeper harus mengirim tepat 1 notifikasi control_war_ticket untuk observer ini (idempoten di tick ke-2).
	sw := scheduler.NewSweeper(tx)
	sw.SetNow(func() time.Time { return now })
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("Sweeper tick 1 gagal: %v", err)
	}
	var count1 int64
	tx.Model(&model.NotificationOutbox{}).Where("target_user_id = ? AND dedupe_key LIKE ?", observer, "ctrl_war:%").Count(&count1)
	if count1 != 1 {
		t.Fatalf("Sweeper tick 1 mau 1 notif ctrl_war untuk observer, dapat %d", count1)
	}
	if _, err := sw.Tick(ctx); err != nil {
		t.Fatalf("Sweeper tick 2 gagal: %v", err)
	}
	var count2 int64
	tx.Model(&model.NotificationOutbox{}).Where("target_user_id = ? AND dedupe_key LIKE ?", observer, "ctrl_war:%").Count(&count2)
	if count2 != 1 {
		t.Fatalf("Sweeper tick 2 harus idempoten (tetap 1 notif), dapat %d", count2)
	}
}
