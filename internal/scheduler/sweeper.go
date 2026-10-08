package scheduler

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"log/slog"
	"time"
)

type Sweeper struct {
	Repo repository.OccurrenceRepository
	Now  func() time.Time
}

func NewSweeper(repo repository.OccurrenceRepository) *Sweeper {
	return &Sweeper{
		Repo: repo,
		Now:  func() time.Time { return time.Now().UTC() },
	}
}

func (s *Sweeper) Tick(ctx context.Context) ([]model.Occurrence, error) {
	return s.Repo.FindOverdueUnacted(ctx, s.Now())
}

func (s *Sweeper) Start(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			found, err := s.Tick(ctx)
			if err != nil {
				slog.Error("sweeper tick gagal", "err", err)
				continue
			}
			if len(found) > 0 {
				slog.Info("sweeper menemukan occurrence overdue", "jumlah", len(found))
			}
			// TODO(Lapis 2): begitu family_links ada, untuk tiap `found` cari Observer yang
			// aktif memantau PatientID-nya, lalu tulis notification_outbox satu baris per
			// Observer. Sekarang cuma dideteksi dan dicatat log, belum dikabarkan ke siapa pun.
		}
	}
}
