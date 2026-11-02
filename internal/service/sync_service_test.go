package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeSyncRepo struct{ called bool }

func (f *fakeSyncRepo) Sync(ctx context.Context, in repository.SyncInput) (repository.SyncResult, error) {
	f.called = true
	return repository.SyncResult{Accepted: len(in.Items) + len(in.Occurrences)}, nil
}

func validOcc() model.Occurrence {
	now := time.Now().UTC()
	return model.Occurrence{
		ID: uuid.NewString(), ItemID: uuid.NewString(), DueAt: now, WindowMin: 120,
		LocalLabel: "07:00", LocalDate: model.DateOnly(now),
		DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone, ClientRev: 1,
	}
}

func TestSync_ValidBatch_ReachesRepo(t *testing.T) {
	repo := &fakeSyncRepo{}
	resp, err := service.NewSyncService(repo).Sync(context.Background(), "p", "d", model.SyncRequest{
		HorizonUntil: time.Now().Add(14 * 24 * time.Hour),
		Items:        []model.SharedItem{{ID: uuid.NewString(), IsActive: true}},
		Occurrences:  []model.Occurrence{validOcc()},
	})
	if err != nil || !repo.called || resp.Accepted != 2 || resp.Rejected == nil {
		t.Fatalf("batch sah harus lolos: resp=%+v err=%v called=%v", resp, err, repo.called)
	}
}

func TestSync_InvalidRows_400BeforeRepo(t *testing.T) {
	long := strings.Repeat("a", 101)
	loud := "LOUD"
	cases := map[string]func(r *model.SyncRequest){
		"horizon lampau":       func(r *model.SyncRequest) { r.HorizonUntil = time.Now().Add(-time.Hour) },
		"horizon terlalu jauh": func(r *model.SyncRequest) { r.HorizonUntil = time.Now().Add(365 * 24 * time.Hour) },
		"item id":              func(r *model.SyncRequest) { r.Items = []model.SharedItem{{ID: "bukan-uuid"}} },
		"label panjang":        func(r *model.SyncRequest) { r.Items = []model.SharedItem{{ID: uuid.NewString(), PublicLabel: &long}} },
		"priority asing":       func(r *model.SyncRequest) { r.Items = []model.SharedItem{{ID: uuid.NewString(), Priority: &loud}} },
		"occ id":               func(r *model.SyncRequest) { r.Occurrences[0].ID = "x" },
		"item_id":              func(r *model.SyncRequest) { r.Occurrences[0].ItemID = "" },
		"due_at kosong":        func(r *model.SyncRequest) { r.Occurrences[0].DueAt = time.Time{} },
		"local_date kosong":    func(r *model.SyncRequest) { r.Occurrences[0].LocalDate = model.DateOnly{} },
		"label jam":            func(r *model.SyncRequest) { r.Occurrences[0].LocalLabel = "7:00" },
		"window nol":           func(r *model.SyncRequest) { r.Occurrences[0].WindowMin = 0 },
		"delivery":             func(r *model.SyncRequest) { r.Occurrences[0].DeliveryState = "SEEN" },
		"outcome":              func(r *model.SyncRequest) { r.Occurrences[0].Outcome = "DONE" },
		"rev negatif":          func(r *model.SyncRequest) { r.Occurrences[0].ClientRev = -1 },
		"batch besar":          func(r *model.SyncRequest) { r.Occurrences = make([]model.Occurrence, 1001) },
		"active_item_ids":      func(r *model.SyncRequest) { r.ActiveItemIDs = &[]string{"bukan-uuid"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := model.SyncRequest{
				HorizonUntil: time.Now().Add(14 * 24 * time.Hour),
				Occurrences:  []model.Occurrence{validOcc()},
			}
			mutate(&req)
			repo := &fakeSyncRepo{}
			_, err := service.NewSyncService(repo).Sync(context.Background(), "p", "d", req)
			if !errors.Is(err, service.ErrValidation) {
				t.Fatalf("mau ErrValidation, dapat %v", err)
			}
			if repo.called {
				t.Fatal("repo tidak boleh dipanggil untuk batch tidak sah")
			}
		})
	}
}
