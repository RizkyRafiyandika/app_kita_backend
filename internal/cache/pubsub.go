package cache

import (
	"context"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const outboxWakeChannel = "appkita:outbox:wake"

// OutboxBroadcaster mengirim sinyal bangun (wake-up) ke semua instance OutboxWorker lewat Redis
// Pub/Sub, sementara payload notifikasi tetap aman di tabel Postgres notification_outbox.
type OutboxBroadcaster struct {
	rdb       *redis.Client
	localWake func()
}

func NewOutboxBroadcaster(rdb *redis.Client, localWake func()) *OutboxBroadcaster {
	return &OutboxBroadcaster{rdb: rdb, localWake: localWake}
}

// Wake membangunkan worker lokal seketika dan menyiarkan sinyal ke instance lain bila Redis aktif.
func (b *OutboxBroadcaster) Wake() {
	if b.localWake != nil {
		b.localWake()
	}
	if b.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := b.rdb.Publish(ctx, outboxWakeChannel, "1").Err(); err != nil {
		slog.Warn("pubsub: gagal publish outbox wake", "err", err)
	}
}

// Subscribe mendengarkan sinyal bangun dari instance lain sampai ctx dibatalkan.
func (b *OutboxBroadcaster) Subscribe(ctx context.Context) {
	if b.rdb == nil || b.localWake == nil {
		return
	}
	ps := b.rdb.Subscribe(ctx, outboxWakeChannel)
	defer func() { _ = ps.Close() }()

	ch := ps.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
			b.localWake()
		}
	}
}
