package scheduler

import (
	"context"
	"log/slog"
	"time"
)

// JanitorJob adalah satu pekerjaan bersih-bersih berkala. Run mengembalikan jumlah baris yang
// disentuh, untuk log.
type JanitorJob struct {
	Name string
	Run  func(ctx context.Context) (int, error)
}

// Janitor menjalankan pekerjaan berkala yang tidak butuh presisi 60 detik seperti sweeper:
// proposal kedaluwarsa (§6.4) dan penghapusan permanen akun (§12.6). Satu job gagal tidak
// menghentikan job lain.
type Janitor struct {
	jobs []JanitorJob
}

func NewJanitor(jobs ...JanitorJob) *Janitor {
	return &Janitor{jobs: jobs}
}

// Tick menjalankan semua job sekali dan mengembalikan error pertama (job berikutnya tetap jalan).
func (j *Janitor) Tick(ctx context.Context) error {
	var first error
	for _, job := range j.jobs {
		n, err := job.Run(ctx)
		if err != nil {
			slog.Error("janitor job gagal", "job", job.Name, "err", err)
			if first == nil {
				first = err
			}
			continue
		}
		if n > 0 {
			slog.Info("janitor job selesai", "job", job.Name, "jumlah", n)
		}
	}
	return first
}

func (j *Janitor) Start(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = j.Tick(ctx)
		}
	}
}
