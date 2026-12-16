package scheduler

import (
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"errors"
	"log/slog"
	"math"
	"time"
)

type OutboxWorker struct {
	outbox   repository.OutboxRepository
	devices  repository.DeviceRepository
	notifier notifier.Notifier
	now      func() time.Time
	wake     chan struct{}

	batchSize   int
	maxBackoff  time.Duration
	maxAttempts int
}

func NewOutboxWorker(outbox repository.OutboxRepository, devices repository.DeviceRepository, n notifier.Notifier) *OutboxWorker {
	return &OutboxWorker{
		outbox:     outbox,
		devices:    devices,
		notifier:   n,
		now:        func() time.Time { return time.Now().UTC() },
		wake:       make(chan struct{}, 1),
		batchSize:  50,
		maxBackoff: 30 * time.Minute,
		// 12 percobaan dengan backoff 1m..30m ~ 4 jam. Kabar dosis yang lebih tua dari itu sudah
		// basi; lebih baik berhenti daripada mengirim "obat jam 07:00" keesokan harinya.
		maxAttempts: 12,
	}
}

// Wake memicu Tick secepatnya tanpa menunggu interval ticker (aman dipanggil dari goroutine mana pun).
func (w *OutboxWorker) Wake() {
	if w.wake == nil {
		return
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// SetNow mengganti sumber waktu (untuk test).
func (w *OutboxWorker) SetNow(fn func() time.Time) { w.now = fn }

// Tick memproses satu batch. Mengembalikan jumlah baris yang diproses (sukses maupun gagal).
func (w *OutboxWorker) Tick(ctx context.Context) (int, error) {
	now := w.now()
	batch, err := w.outbox.ClaimBatch(ctx, now, w.batchSize)
	if err != nil {
		return 0, err
	}
	for i := range batch {
		w.process(ctx, &batch[i], now)
	}
	return len(batch), nil
}

func (w *OutboxWorker) process(ctx context.Context, item *model.NotificationOutbox, now time.Time) {
	// Notifikasi ber-TTL (mis. sync_request) tidak berguna lagi setelah lewat: sweeper sudah
	// mengambil keputusan tanpa jawabannya. Berhenti, jangan kirim terlambat.
	if item.Expired(now) {
		if err := w.outbox.MarkAbandoned(ctx, item.ID, "kedaluwarsa sebelum terkirim", now); err != nil {
			slog.Error("outbox MarkAbandoned (kedaluwarsa) gagal", "id", item.ID, "err", err)
		}
		return
	}

	var (
		device *model.Device
		err    error
	)
	if item.TargetDeviceID != nil {
		device, err = w.devices.FindByID(ctx, *item.TargetDeviceID)
	} else {
		device, err = w.devices.FindActiveByUser(ctx, item.TargetUserID)
	}
	if err != nil || device == nil || device.FCMToken == nil {
		w.fail(ctx, item, "tidak ada device tujuan dengan fcm_token", now)
		return
	}
	token := *device.FCMToken

	sendErr := w.notifier.Send(ctx, token, notifier.Message{
		Title: item.Payload.Title,
		Body:  item.Payload.Body,
		Data:  item.Payload.Data,
		TTL:   remainingTTL(item, now),
	})

	switch {
	case sendErr == nil:
		if err := w.outbox.MarkSent(ctx, item.ID, now); err != nil {
			slog.Error("outbox MarkSent gagal", "id", item.ID, "err", err)
		}
		if item.TargetDeviceID != nil && !device.IsActive {
			if err := w.devices.ClearToken(ctx, token); err != nil {
				slog.Error("outbox ClearToken (device nonaktif) gagal", "err", err)
			}
		}

	case errors.Is(sendErr, notifier.ErrTokenGone):
		if err := w.devices.ClearToken(ctx, token); err != nil {
			slog.Error("outbox ClearToken gagal", "err", err)
		}
		if err := w.outbox.MarkSent(ctx, item.ID, now); err != nil {
			slog.Error("outbox MarkSent (token gone) gagal", "id", item.ID, "err", err)
		}
		slog.Info("outbox: token mati dihapus", "target", item.TargetUserID)

	default:
		// ErrInvalidArgument atau error jaringan sementara: backoff, coba lagi nanti.
		w.fail(ctx, item, sendErr.Error(), now)
	}
}

func (w *OutboxWorker) fail(ctx context.Context, item *model.NotificationOutbox, msg string, now time.Time) {
	if item.Attempts+1 >= w.maxAttempts {
		if err := w.outbox.MarkAbandoned(ctx, item.ID, msg, now); err != nil {
			slog.Error("outbox MarkAbandoned gagal", "id", item.ID, "err", err)
		}
		slog.Warn("outbox: notifikasi dihentikan setelah batas percobaan",
			"id", item.ID, "target", item.TargetUserID, "attempts", item.Attempts+1, "err", msg)
		return
	}
	next := now.Add(w.backoff(item.Attempts))
	if err := w.outbox.MarkFailed(ctx, item.ID, msg, next); err != nil {
		slog.Error("outbox MarkFailed gagal", "id", item.ID, "err", err)
	}
}

// remainingTTL: sisa umur notifikasi ber-TTL, supaya FCM juga membuangnya tepat waktu walau
// pengirimannya sempat di-retry. 0 = tanpa TTL.
func remainingTTL(item *model.NotificationOutbox, now time.Time) time.Duration {
	if item.Payload.TTLSeconds <= 0 {
		return 0
	}
	left := item.CreatedAt.Add(time.Duration(item.Payload.TTLSeconds) * time.Second).Sub(now)
	if left < time.Second {
		return time.Second
	}
	return left
}

// backoff eksponensial: 1m, 2m, 4m, ... dibatasi maxBackoff. attempts adalah jumlah kegagalan
// SEBELUM percobaan ini.
func (w *OutboxWorker) backoff(attempts int) time.Duration {
	if attempts < 0 {
		attempts = 0
	}
	d := time.Minute * time.Duration(math.Pow(2, float64(attempts)))
	if d <= 0 || d > w.maxBackoff {
		return w.maxBackoff
	}
	return d
}

func (w *OutboxWorker) Start(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	runTick := func() {
		n, err := w.Tick(ctx)
		if err != nil {
			slog.Error("outbox worker tick gagal", "err", err)
			return
		}
		if n > 0 {
			slog.Info("outbox worker memproses batch", "jumlah", n)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runTick()
		case <-w.wake:
			runTick()
		}
	}
}
