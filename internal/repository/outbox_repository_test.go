package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// newOutboxItem membuat baris outbox minimal untuk test.
func newOutboxItem(target, dedupe string, sendAfter time.Time) *model.NotificationOutbox {
	return &model.NotificationOutbox{
		ID:           uuid.NewString(),
		TargetUserID: target,
		Payload:      model.NotifPayload{Title: "T", Body: "B"},
		DedupeKey:    dedupe,
		SendAfter:    sendAfter,
	}
}

// testNow: ClaimBatch bekerja di seluruh tabel, jadi test memakai jam di tahun 2001. Baris
// committed dari test/proses lain (send_after = waktu sekarang) tidak pernah jatuh tempo di jam
// itu dan tidak ikut terklaim.
var testNow = time.Date(2001, 1, 1, 12, 0, 0, 0, time.UTC)

func TestOutboxRepository_EnqueueIsIdempotentOnDedupeKey(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	repo := repository.NewOutboxRepository(tx)
	target := uuid.NewString()
	now := testNow

	// dedupe_key sama dienqueue dua kali -> hanya satu baris, tidak error (ON CONFLICT DO NOTHING).
	a := newOutboxItem(target, "occ-1:missed", now)
	b := newOutboxItem(target, "occ-1:missed", now) // id beda, dedupe_key sama
	if inserted, err := repo.Enqueue(ctx, tx, a); err != nil || !inserted {
		t.Fatalf("enqueue pertama: inserted=%v err=%v", inserted, err)
	}
	if inserted, err := repo.Enqueue(ctx, tx, b); err != nil || inserted {
		t.Fatalf("enqueue kedua (dedupe sama) harus tidak error dan inserted=false: inserted=%v err=%v", inserted, err)
	}

	var count int64
	if err := tx.Model(&model.NotificationOutbox{}).Where("dedupe_key = ?", "occ-1:missed").Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("dedupe gagal: dapat %d baris, mau 1", count)
	}
}

func TestOutboxRepository_ClaimBatch_OnlyDueAndUnsent(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	repo := repository.NewOutboxRepository(tx)
	target := uuid.NewString()
	now := testNow

	due := newOutboxItem(target, "due", now.Add(-time.Minute))    // sudah waktunya -> harus terklaim
	future := newOutboxItem(target, "future", now.Add(time.Hour)) // belum waktunya -> jangan terklaim
	sent := newOutboxItem(target, "sent", now.Add(-time.Minute))  // sudah terkirim -> jangan terklaim
	sentAt := now.Add(-30 * time.Second)
	sent.SentAt = &sentAt

	for _, it := range []*model.NotificationOutbox{due, future, sent} {
		if _, err := repo.Enqueue(ctx, tx, it); err != nil {
			t.Fatalf("enqueue %s: %v", it.DedupeKey, err)
		}
	}

	got, err := repo.ClaimBatch(ctx, now, 10)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("claim dapat %d baris, mau 1 (hanya yang due & unsent)", len(got))
	}
	if got[0].DedupeKey != "due" {
		t.Fatalf("yang terklaim %q, mau %q", got[0].DedupeKey, "due")
	}
	if got[0].Payload.Title == "" {
		t.Fatalf("payload jsonb harus ikut terbaca, dapat %+v", got[0].Payload)
	}

	// Lease: baris yang baru diklaim tidak boleh diklaim lagi oleh worker lain.
	again, err := repo.ClaimBatch(ctx, now, 10)
	if err != nil || len(again) != 0 {
		t.Fatalf("klaim kedua harus kosong selama lease, dapat %d err=%v", len(again), err)
	}
	// Setelah lease habis, baris yang belum MarkSent bisa diklaim ulang.
	if later, _ := repo.ClaimBatch(ctx, now.Add(3*time.Minute), 10); len(later) != 1 {
		t.Fatalf("setelah lease habis harus bisa diklaim lagi, dapat %d", len(later))
	}

	// Baris yang sudah ditinggalkan tidak pernah diklaim lagi.
	if err := repo.MarkAbandoned(ctx, due.ID, "menyerah", now); err != nil {
		t.Fatalf("MarkAbandoned: %v", err)
	}
	if late, _ := repo.ClaimBatch(ctx, now.Add(time.Hour), 10); len(late) != 1 || late[0].DedupeKey != "future" {
		t.Fatalf("hanya 'future' yang boleh terklaim satu jam kemudian, dapat %+v", late)
	}
}

func TestOutboxRepository_MarkSent(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	repo := repository.NewOutboxRepository(tx)
	item := newOutboxItem(uuid.NewString(), "to-send", time.Now().UTC().Add(-time.Minute))
	if _, err := repo.Enqueue(ctx, tx, item); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	now := testNow
	if err := repo.MarkSent(ctx, item.ID, now); err != nil {
		t.Fatalf("mark sent: %v", err)
	}

	// Setelah sent, tidak boleh terklaim lagi.
	got, err := repo.ClaimBatch(ctx, now.Add(time.Hour), 10)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("baris terkirim masih terklaim: %d", len(got))
	}
}

func TestOutboxRepository_MarkFailed_IncrementsAndBacksOff(t *testing.T) {
	db := setupTestDB(t)
	tx := withTx(t, db)
	ctx := context.Background()

	repo := repository.NewOutboxRepository(tx)
	now := testNow
	item := newOutboxItem(uuid.NewString(), "will-fail", now.Add(-time.Minute))
	if _, err := repo.Enqueue(ctx, tx, item); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	next := now.Add(5 * time.Minute)
	if err := repo.MarkFailed(ctx, item.ID, "fcm timeout", next); err != nil {
		t.Fatalf("mark failed: %v", err)
	}

	var row model.NotificationOutbox
	if err := tx.First(&row, "id = ?", item.ID).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if row.Attempts != 1 {
		t.Fatalf("attempts = %d, mau 1", row.Attempts)
	}
	if row.LastError == nil || *row.LastError != "fcm timeout" {
		t.Fatalf("last_error = %v, mau 'fcm timeout'", row.LastError)
	}
	if row.SentAt != nil {
		t.Fatal("baris gagal tidak boleh ter-set sent_at")
	}

	// Dengan send_after digeser ke depan, belum boleh terklaim pada `now`...
	if got, _ := repo.ClaimBatch(ctx, now, 10); len(got) != 0 {
		t.Fatalf("belum waktunya tapi terklaim: %d", len(got))
	}
	// ...tapi terklaim lagi setelah waktu backoff lewat.
	if got, _ := repo.ClaimBatch(ctx, next.Add(time.Second), 10); len(got) != 1 {
		t.Fatalf("setelah backoff harus terklaim lagi, dapat %d", len(got))
	}
}
