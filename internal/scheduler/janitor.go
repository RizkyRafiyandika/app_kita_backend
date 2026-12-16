package scheduler

import (
	"app-kita/internal/cache"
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
	jobs    []JanitorJob
	locker  cache.Locker
	lockKey string
	lockTTL time.Duration
}

func NewJanitor(jobs ...JanitorJob) *Janitor {
	return &Janitor{jobs: jobs, locker: cache.NoopLocker{}}
}

// WithLocker memasang distributed lock agar job pembersihan berkala tidak jalan ganda di multi-instance.
func (j *Janitor) WithLocker(l cache.Locker, key string, ttl time.Duration) *Janitor {
	if l != nil {
		j.locker = l
		j.lockKey = key
		j.lockTTL = ttl
	}
	return j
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

// TickLocked menjalankan Tick hanya jika distributed lock berhasil diperoleh.
func (j *Janitor) TickLocked(ctx context.Context) (bool, error) {
	if j.locker != nil && j.lockKey != "" && j.lockTTL > 0 {
		release, ok, err := j.locker.Acquire(ctx, j.lockKey, j.lockTTL)
		if err != nil {
			slog.Warn("janitor: gagal ambil distributed lock, lanjut fail-open", "key", j.lockKey, "err", err)
		} else if !ok {
			return false, nil
		} else {
			defer release(context.Background())
		}
	}
	return true, j.Tick(ctx)
}

func (j *Janitor) Start(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = j.TickLocked(ctx)
		}
	}
}
