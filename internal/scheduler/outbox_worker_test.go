package scheduler_test

import (
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/scheduler"
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

// --- fakes: worker memakai interface, jadi test ini murni tanpa DB. ---

type fakeOutbox struct {
	claim     []model.NotificationOutbox
	sent      []string
	failed    []failRec
	abandoned []string
	claimErr  error
}

type failRec struct {
	id   string
	msg  string
	next time.Time
}

func (f *fakeOutbox) Enqueue(ctx context.Context, tx *gorm.DB, item *model.NotificationOutbox) (bool, error) {
	return true, nil // tidak dipakai di worker
}
func (f *fakeOutbox) MarkAbandoned(ctx context.Context, id, msg string, now time.Time) error {
	f.abandoned = append(f.abandoned, id)
	return nil
}
func (f *fakeOutbox) ClaimBatch(ctx context.Context, now time.Time, limit int) ([]model.NotificationOutbox, error) {
	return f.claim, f.claimErr
}
func (f *fakeOutbox) MarkSent(ctx context.Context, id string, now time.Time) error {
	f.sent = append(f.sent, id)
	return nil
}
func (f *fakeOutbox) MarkFailed(ctx context.Context, id, msg string, next time.Time) error {
	f.failed = append(f.failed, failRec{id, msg, next})
	return nil
}

type fakeDevices struct {
	token        string
	notFound     bool
	clearedToken string
	byID         map[string]*model.Device
}

func (f *fakeDevices) Upsert(ctx context.Context, d *model.Device) error { return nil }
func (f *fakeDevices) FindByID(ctx context.Context, id string) (*model.Device, error) {
	if d, ok := f.byID[id]; ok {
		return d, nil
	}
	return nil, errors.New("not found")
}
func (f *fakeDevices) FindLatestActive(ctx context.Context, userID string) (*model.Device, error) {
	return f.FindActiveByUser(ctx, userID)
}
func (f *fakeDevices) FindActiveByUser(ctx context.Context, userID string) (*model.Device, error) {
	if f.notFound {
		return nil, errors.New("not found")
	}
	tok := f.token
	return &model.Device{ID: "d1", UserID: userID, FCMToken: &tok, IsActive: true}, nil
}
func (f *fakeDevices) ClearToken(ctx context.Context, token string) error {
	f.clearedToken = token
	return nil
}
func (f *fakeDevices) FindStaleDevices(ctx context.Context, cutoff time.Time) ([]model.Device, error) {
	return nil, nil
}

type fakeNotifier struct {
	err  error
	sent int
	last notifier.Message
}

func (f *fakeNotifier) Send(ctx context.Context, token string, msg notifier.Message) error {
	f.sent++
	f.last = msg
	return f.err
}

func oneItem(target string) []model.NotificationOutbox {
	return []model.NotificationOutbox{{
		ID:           "o1",
		TargetUserID: target,
		DedupeKey:    "occ:overdue",
		Payload:      model.NotifPayload{Title: "T", Body: "B"},
	}}
}

func newWorker(ob *fakeOutbox, dv *fakeDevices, nt *fakeNotifier) *scheduler.OutboxWorker {
	w := scheduler.NewOutboxWorker(ob, dv, nt)
	w.SetNow(func() time.Time { return time.Unix(1_000_000, 0).UTC() })
	return w
}

func TestOutboxWorker_Success_MarksSent(t *testing.T) {
	ob := &fakeOutbox{claim: oneItem("u1")}
	dv := &fakeDevices{token: "tok-aktif"}
	nt := &fakeNotifier{}

	w := newWorker(ob, dv, nt)
	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if nt.sent != 1 {
		t.Fatalf("notifier dipanggil %d, mau 1", nt.sent)
	}
	if len(ob.sent) != 1 || ob.sent[0] != "o1" {
		t.Fatalf("MarkSent = %v, mau [o1]", ob.sent)
	}
	if len(ob.failed) != 0 {
		t.Fatalf("tidak boleh ada MarkFailed: %v", ob.failed)
	}
}

func TestOutboxWorker_TokenGone_ClearsTokenAndMarksSent(t *testing.T) {
	ob := &fakeOutbox{claim: oneItem("u1")}
	dv := &fakeDevices{token: "tok-mati"}
	nt := &fakeNotifier{err: notifier.ErrTokenGone}

	w := newWorker(ob, dv, nt)
	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if dv.clearedToken != "tok-mati" {
		t.Fatalf("token mati harus dihapus, clearedToken = %q", dv.clearedToken)
	}
	// Token mati = berhenti retry: tandai sent, bukan failed.
	if len(ob.sent) != 1 {
		t.Fatalf("token gone harus MarkSent (stop retry), sent = %v", ob.sent)
	}
	if len(ob.failed) != 0 {
		t.Fatalf("token gone tidak boleh MarkFailed: %v", ob.failed)
	}
}

func TestOutboxWorker_TransientError_BacksOff(t *testing.T) {
	ob := &fakeOutbox{claim: oneItem("u1")}
	dv := &fakeDevices{token: "tok"}
	nt := &fakeNotifier{err: errors.New("fcm 503")}

	w := newWorker(ob, dv, nt)
	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if len(ob.sent) != 0 {
		t.Fatalf("error sementara tidak boleh MarkSent: %v", ob.sent)
	}
	if len(ob.failed) != 1 {
		t.Fatalf("error sementara harus MarkFailed sekali, dapat %v", ob.failed)
	}
	// attempts awal 0 -> backoff 1 menit dari now.
	wantNext := time.Unix(1_000_000, 0).UTC().Add(time.Minute)
	if !ob.failed[0].next.Equal(wantNext) {
		t.Fatalf("send_after berikutnya = %v, mau %v (backoff 1m)", ob.failed[0].next, wantNext)
	}
	if dv.clearedToken != "" {
		t.Fatal("error sementara tidak boleh menghapus token")
	}
}

func TestOutboxWorker_NoActiveDevice_BacksOff(t *testing.T) {
	ob := &fakeOutbox{claim: oneItem("u1")}
	dv := &fakeDevices{notFound: true}
	nt := &fakeNotifier{}

	w := newWorker(ob, dv, nt)
	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if nt.sent != 0 {
		t.Fatal("tidak ada device: notifier tidak boleh dipanggil")
	}
	if len(ob.failed) != 1 {
		t.Fatalf("tidak ada device harus MarkFailed (backoff), dapat %v", ob.failed)
	}
}

func TestOutboxWorker_GivesUpAfterMaxAttempts(t *testing.T) {
	items := oneItem("u1")
	items[0].Attempts = 11 // percobaan ini yang ke-12
	ob := &fakeOutbox{claim: items}
	w := newWorker(ob, &fakeDevices{token: "tok"}, &fakeNotifier{err: errors.New("jaringan putus")})

	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(ob.abandoned) != 1 || len(ob.failed) != 0 {
		t.Fatalf("percobaan ke-12 harus abandoned, bukan dijadwalkan ulang: abandoned=%v failed=%v", ob.abandoned, ob.failed)
	}
}

func syncRequestItem(createdAt time.Time) []model.NotificationOutbox {
	return []model.NotificationOutbox{{
		ID:           "o1",
		TargetUserID: "patient",
		DedupeKey:    "sync_request:patient:202610220900",
		Payload: model.NotifPayload{
			Data:       map[string]string{"type": model.NotifSyncRequest},
			TTLSeconds: 600,
		},
		CreatedAt: createdAt,
	}}
}

// sync_request yang sudah lewat TTL tidak dikirim: sweeper sudah memutuskan tanpa jawabannya.
func TestOutboxWorker_ExpiredItem_AbandonedWithoutSending(t *testing.T) {
	now := time.Unix(1_000_000, 0).UTC()
	ob := &fakeOutbox{claim: syncRequestItem(now.Add(-11 * time.Minute))}
	nt := &fakeNotifier{}

	if _, err := newWorker(ob, &fakeDevices{token: "tok"}, nt).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if nt.sent != 0 {
		t.Fatalf("notifikasi kedaluwarsa tidak boleh dikirim, terkirim %d", nt.sent)
	}
	if len(ob.abandoned) != 1 || len(ob.sent) != 0 {
		t.Fatalf("mau abandoned, dapat abandoned=%v sent=%v", ob.abandoned, ob.sent)
	}
}

// TTL yang diteruskan ke FCM adalah sisa umurnya, dan pesan tanpa judul/isi adalah data message.
func TestOutboxWorker_SyncRequest_SentAsDataMessageWithRemainingTTL(t *testing.T) {
	now := time.Unix(1_000_000, 0).UTC()
	ob := &fakeOutbox{claim: syncRequestItem(now.Add(-4 * time.Minute))}
	nt := &fakeNotifier{}

	if _, err := newWorker(ob, &fakeDevices{token: "tok"}, nt).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if nt.sent != 1 || len(ob.sent) != 1 {
		t.Fatalf("mau terkirim sekali, dapat sent=%d marked=%v", nt.sent, ob.sent)
	}
	if !nt.last.DataOnly() || nt.last.TTL != 6*time.Minute || nt.last.Data["type"] != model.NotifSyncRequest {
		t.Fatalf("pesan salah: %+v", nt.last)
	}
}

// Push ber-target_device_id dikirim ke device itu walau nonaktif (HP lama yang dipindahkan), lalu
// tokennya dilepas supaya HP itu tidak menerima apa pun lagi.
func TestOutboxWorker_TargetDevice_SendsToInactiveDeviceThenClearsToken(t *testing.T) {
	target := "dev-lama"
	ob := &fakeOutbox{claim: []model.NotificationOutbox{{
		ID: "o1", TargetUserID: "u1", TargetDeviceID: &target, DedupeKey: "session_moved:x",
		Payload: model.NotifPayload{Title: "Akunmu dipindahkan", Body: "B"},
	}}}
	tok := "tok-lama"
	dv := &fakeDevices{token: "tok-aktif", byID: map[string]*model.Device{
		target: {ID: target, UserID: "u1", FCMToken: &tok, IsActive: false},
	}}
	nt := &fakeNotifier{}

	if _, err := newWorker(ob, dv, nt).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if nt.sent != 1 || nt.last.Title != "Akunmu dipindahkan" {
		t.Fatalf("push harus terkirim ke HP lama, sent=%d last=%+v", nt.sent, nt.last)
	}
	if dv.clearedToken != tok {
		t.Fatalf("token HP lama yang nonaktif harus dilepas, clearedToken = %q", dv.clearedToken)
	}
	if len(ob.sent) != 1 {
		t.Fatalf("MarkSent = %v", ob.sent)
	}
}

// Target device aktif (permintaan pindah ke HP aktif): token tetap dipakai.
func TestOutboxWorker_TargetDevice_ActiveKeepsToken(t *testing.T) {
	target := "dev-aktif"
	ob := &fakeOutbox{claim: []model.NotificationOutbox{{
		ID: "o1", TargetUserID: "u1", TargetDeviceID: &target, DedupeKey: "device_transfer_request:x",
		Payload: model.NotifPayload{Title: "Izinkan pindah?", Body: "B"},
	}}}
	tok := "tok-aktif"
	dv := &fakeDevices{byID: map[string]*model.Device{target: {ID: target, UserID: "u1", FCMToken: &tok, IsActive: true}}}

	if _, err := newWorker(ob, dv, &fakeNotifier{}).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if dv.clearedToken != "" {
		t.Fatalf("token HP aktif tidak boleh dilepas, clearedToken = %q", dv.clearedToken)
	}
}
