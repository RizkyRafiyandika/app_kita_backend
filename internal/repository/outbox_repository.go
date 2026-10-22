package repository

import (
	"app-kita/internal/model"
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// claimLease: baris yang diklaim worker disembunyikan selama ini. Kalau worker mati sebelum
// MarkSent/MarkFailed, baris itu otomatis bisa diklaim lagi setelah lease habis.
const claimLease = 2 * time.Minute

type OutboxRepository interface {
	// Enqueue idempoten lewat dedupe_key. inserted=false berarti niat yang sama sudah ada.
	Enqueue(ctx context.Context, tx *gorm.DB, item *model.NotificationOutbox) (inserted bool, err error)
	// ClaimBatch mengambil baris yang jatuh tempo dan sekaligus memberinya lease, dalam satu
	// statement. Aman dipanggil dari beberapa worker/instance bersamaan.
	ClaimBatch(ctx context.Context, now time.Time, limit int) ([]model.NotificationOutbox, error)
	MarkSent(ctx context.Context, id string, now time.Time) error
	MarkFailed(ctx context.Context, id string, errMsg string, nextAttemptAt time.Time) error
	// MarkAbandoned: worker berhenti mencoba (batas percobaan habis).
	MarkAbandoned(ctx context.Context, id string, errMsg string, now time.Time) error
}

type outboxRepository struct {
	db *gorm.DB
}

func NewOutboxRepository(db *gorm.DB) OutboxRepository {
	return &outboxRepository{db: db}
}

func (r *outboxRepository) Enqueue(ctx context.Context, tx *gorm.DB, item *model.NotificationOutbox) (bool, error) {
	res := tx.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "dedupe_key"}},
			DoNothing: true,
		}).
		Create(item)
	return res.RowsAffected > 0, res.Error
}

func (r *outboxRepository) ClaimBatch(ctx context.Context, now time.Time, limit int) ([]model.NotificationOutbox, error) {
	var rows []model.NotificationOutbox
	// SELECT ... FOR UPDATE SKIP LOCKED di luar transaksi melepas kuncinya seketika, jadi dua
	// worker bisa mengirim baris yang sama. UPDATE ... RETURNING mengklaim dan memberi lease dalam
	// satu statement atomik.
	err := r.db.WithContext(ctx).Raw(`
		UPDATE notification_outbox SET send_after = ?
		WHERE id IN (
			SELECT id FROM notification_outbox
			WHERE sent_at IS NULL AND abandoned_at IS NULL AND send_after <= ?
			ORDER BY send_after
			LIMIT ?
			FOR UPDATE SKIP LOCKED)
		RETURNING *`,
		now.Add(claimLease), now, limit,
	).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *outboxRepository) MarkSent(ctx context.Context, id string, now time.Time) error {
	res := r.db.WithContext(ctx).
		Model(&model.NotificationOutbox{}).
		Where("id = ?", id).
		Updates(map[string]any{"sent_at": now, "last_error": nil})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("outbox: MarkSent tidak menemukan baris id " + id)
	}
	return nil
}

func (r *outboxRepository) MarkAbandoned(ctx context.Context, id string, errMsg string, now time.Time) error {
	return r.db.WithContext(ctx).
		Model(&model.NotificationOutbox{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"attempts":     gorm.Expr("attempts + 1"),
			"last_error":   errMsg,
			"abandoned_at": now,
		}).Error
}

func (r *outboxRepository) MarkFailed(ctx context.Context, id string, errMsg string, nextAttemptAt time.Time) error {
	res := r.db.WithContext(ctx).
		Model(&model.NotificationOutbox{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"attempts":   gorm.Expr("attempts + 1"),
			"last_error": errMsg,
			"send_after": nextAttemptAt,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("outbox: MarkFailed tidak menemukan baris id " + id)
	}
	return nil
}
