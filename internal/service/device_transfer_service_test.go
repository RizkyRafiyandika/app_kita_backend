package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/model"
	"strings"
	"testing"
	"time"
)

const phoneC = "0192b3c4-cccc-7000-8000-00000000000c"

type transferEnv struct {
	*testEnv
	tr   DeviceTransferService
	a, b *model.AuthResponse
	// Principal disimpan di awal: test memajukan jam melewati umur access token.
	principalA, principalB authn.Principal
}

// newTransferEnv: HP A (lama, aktif, punya token FCM) dan HP B (baru, sudah login, belum aktif).
func newTransferEnv(t *testing.T) *transferEnv {
	t.Helper()
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)
	nameA, nameB, tok := "Samsung A14", "Redmi Note 12", "fcm-hp-a"
	e.repo.devices[phoneA].DeviceName = &nameA
	e.repo.devices[phoneA].FCMToken = &tok
	e.repo.devices[phoneB].DeviceName = &nameB
	return &transferEnv{
		testEnv:    e,
		tr:         NewDeviceTransferService(e.repo, DeviceTransferConfig{Now: e.clock.Now}),
		a:          a,
		b:          b,
		principalA: e.principal(t, a.AccessToken),
		principalB: e.principal(t, b.AccessToken),
	}
}

func (e *transferEnv) pA(*testing.T) authn.Principal { return e.principalA }
func (e *transferEnv) pB(*testing.T) authn.Principal { return e.principalB }

func (e *transferEnv) request(t *testing.T) *model.TransferView {
	t.Helper()
	v, created, err := e.tr.Request(ctx, e.pB(t), "")
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if !created {
		t.Fatal("permintaan pertama harus created=true")
	}
	return v
}

func (e *transferEnv) outboxOfType(typ string) []*model.NotificationOutbox {
	var out []*model.NotificationOutbox
	for _, o := range e.repo.outbox {
		if o.Payload.Data["type"] == typ {
			out = append(out, o)
		}
	}
	return out
}

// assertMoved: HP B aktif, HP A nonaktif dengan sesi dicabut "moved" (401 session_moved di
// session-check maupun refresh), dan HP A mendapat tepat satu push "akunmu dipindahkan".
func (e *transferEnv) assertMoved(t *testing.T) {
	t.Helper()
	if !e.repo.devices[phoneB].IsActive || e.repo.devices[phoneA].IsActive {
		t.Fatalf("mau B aktif & A nonaktif, dapat A=%v B=%v", e.repo.devices[phoneA].IsActive, e.repo.devices[phoneB].IsActive)
	}
	assertRevoked(t, e.repo.sessions[e.principalA.SessionID], model.RevokeMoved)
	assertErr(t, e.svc.CheckSession(ctx, e.pA(t).SessionID), authn.ErrSessionMoved)
	_, err := e.refresh(e.a.RefreshToken, phoneA)
	assertErr(t, err, authn.ErrSessionMoved)
	if err := e.svc.CheckSession(ctx, e.pB(t).SessionID); err != nil {
		t.Fatalf("sesi HP B harus tetap hidup: %v", err)
	}
	// Token FCM HP lama belum dilepas: push session_moved harus sampai dulu (worker yang melepas).
	if e.repo.devices[phoneA].FCMToken == nil {
		t.Fatal("token FCM HP lama dilepas terlalu cepat; push 'dipindahkan' tidak akan sampai")
	}

	moved := e.outboxOfType(model.NotifSessionRevoked)
	if len(moved) != 1 {
		t.Fatalf("mau 1 push session_revoked, dapat %d", len(moved))
	}
	o := moved[0]
	if o.TargetDeviceID == nil || *o.TargetDeviceID != phoneA {
		t.Errorf("push session_revoked harus ke HP A, target = %v", o.TargetDeviceID)
	}
	if o.Payload.Data["reason"] != model.RevokeMoved || o.Payload.Data["channel"] != model.AndroidChannelFamilyAlert {
		t.Errorf("data push = %v", o.Payload.Data)
	}
	if o.Payload.Title != "Akunmu dipindahkan ke HP lain" || !strings.Contains(o.Payload.Body, "Redmi Note 12") {
		t.Errorf("teks push = %q / %q", o.Payload.Title, o.Payload.Body)
	}
}

func TestTransfer_RequestThenApproveMovesAccount(t *testing.T) {
	e := newTransferEnv(t)
	v := e.request(t)

	if v.Status != model.TransferPending {
		t.Fatalf("status = %s", v.Status)
	}
	if v.FromDevice == nil || v.FromDevice.DeviceName == nil || *v.FromDevice.DeviceName != "Samsung A14" || v.FromDevice.LastSeenAt == nil {
		t.Errorf("from_device = %+v", v.FromDevice)
	}
	if v.ToDevice.DeviceName == nil || *v.ToDevice.DeviceName != "Redmi Note 12" {
		t.Errorf("to_device = %+v", v.ToDevice)
	}
	if want := e.clock.Now().Add(24 * time.Hour); !v.AutoApproveAt.Equal(want) {
		t.Errorf("auto_approve_at = %v, mau %v", v.AutoApproveAt, want)
	}
	// Selama menunggu, tidak ada yang berubah: HP A tetap aktif, HP B tetap belum aktif.
	if !e.repo.devices[phoneA].IsActive || e.repo.devices[phoneB].IsActive {
		t.Fatal("permintaan saja tidak boleh memindahkan akun")
	}

	reqs := e.outboxOfType(model.NotifDeviceTransferRequest)
	if len(reqs) != 1 {
		t.Fatalf("mau 1 push permintaan pindah, dapat %d", len(reqs))
	}
	if r := reqs[0]; r.TargetDeviceID == nil || *r.TargetDeviceID != phoneA ||
		r.Payload.Data["transfer_id"] != v.ID || !strings.Contains(r.Payload.Body, "Redmi Note 12") ||
		r.Payload.TTLSeconds != int((24*time.Hour)/time.Second) {
		t.Errorf("push permintaan = %+v (target %v)", r.Payload, r.TargetDeviceID)
	}

	in, err := e.tr.Incoming(ctx, e.pA(t))
	if err != nil || in == nil || in.ID != v.ID {
		t.Fatalf("Incoming HP A = %+v, %v", in, err)
	}
	if none, err := e.tr.Incoming(ctx, e.pB(t)); err != nil || none != nil {
		t.Fatalf("HP B tidak punya permintaan masuk, dapat %+v, %v", none, err)
	}

	done, err := e.tr.Approve(ctx, e.pA(t), v.ID, "")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if done.Status != model.TransferCompleted || done.ResolvedAt == nil {
		t.Fatalf("hasil approve = %+v", done)
	}
	e.assertMoved(t)

	// Aksi kedua ditolak: transfer sudah selesai. (Lewat HTTP, HP A sudah kena 401 session_moved
	// di requireActiveSession sebelum sampai ke sini.)
	_, err = e.tr.Reject(ctx, e.pA(t), v.ID)
	assertErr(t, err, ErrTransferNotPending)
}

func TestTransfer_RejectKeepsOldPhone(t *testing.T) {
	e := newTransferEnv(t)
	v := e.request(t)

	got, err := e.tr.Reject(ctx, e.pA(t), v.ID)
	if err != nil || got.Status != model.TransferRejected || got.ResolvedAt == nil {
		t.Fatalf("Reject = %+v, %v", got, err)
	}
	if !e.repo.devices[phoneA].IsActive || e.repo.devices[phoneB].IsActive {
		t.Fatal("ditolak: HP A tetap aktif")
	}
	if err := e.svc.CheckSession(ctx, e.pA(t).SessionID); err != nil {
		t.Fatalf("sesi HP A tidak boleh dicabut: %v", err)
	}
	_, err = e.tr.Approve(ctx, e.pA(t), v.ID, "")
	assertErr(t, err, ErrTransferNotPending)
	_, err = e.tr.Cancel(ctx, e.pB(t), v.ID)
	assertErr(t, err, ErrTransferNotPending)

	// Yang ditolak tidak ikut disetujui otomatis.
	e.clock.Advance(25 * time.Hour)
	if n, err := e.tr.AutoApproveDue(ctx); err != nil || n != 0 {
		t.Fatalf("AutoApproveDue = %d, %v", n, err)
	}
	// HP B boleh meminta lagi.
	if _, created, err := e.tr.Request(ctx, e.pB(t), ""); err != nil || !created {
		t.Fatalf("minta ulang = created %v, %v", created, err)
	}
}

// Hanya HP asal yang boleh menyetujui / menolak, hanya HP tujuan yang boleh membatalkan, dan HP
// lain tidak bisa melihatnya sama sekali (404, bukan 403, supaya id tidak bisa ditebak).
func TestTransfer_Permissions(t *testing.T) {
	e := newTransferEnv(t)
	v := e.request(t)
	c := e.login(t, phoneC)
	pC := e.principal(t, c.AccessToken)

	_, err := e.tr.Approve(ctx, e.pB(t), v.ID, "")
	assertErr(t, err, ErrTransferNotFound)
	_, err = e.tr.Reject(ctx, e.pB(t), v.ID)
	assertErr(t, err, ErrTransferNotFound)
	_, err = e.tr.Cancel(ctx, e.pA(t), v.ID)
	assertErr(t, err, ErrTransferNotFound)
	_, err = e.tr.Get(ctx, pC, v.ID)
	assertErr(t, err, ErrTransferNotFound)
	_, err = e.tr.Get(ctx, e.pB(t), "bukan-uuid")
	assertErr(t, err, ErrTransferNotFound)
	_, err = e.tr.Get(ctx, e.pB(t), "0192b3c4-0000-7000-8000-00000000ffff")
	assertErr(t, err, ErrTransferNotFound)

	for name, p := range map[string]authn.Principal{"asal": e.pA(t), "tujuan": e.pB(t)} {
		if got, err := e.tr.Get(ctx, p, v.ID); err != nil || got.ID != v.ID {
			t.Errorf("Get oleh HP %s = %+v, %v", name, got, err)
		}
	}

	got, err := e.tr.Cancel(ctx, e.pB(t), v.ID)
	if err != nil || got.Status != model.TransferCancelled {
		t.Fatalf("Cancel = %+v, %v", got, err)
	}
	if in, err := e.tr.Incoming(ctx, e.pA(t)); err != nil || in != nil {
		t.Fatalf("setelah dibatalkan tidak ada permintaan masuk, dapat %+v, %v", in, err)
	}
}

// Tanpa jawaban 24 jam, permintaan disetujui saat dibaca (malas), tanpa menunggu janitor.
func TestTransfer_LazyAutoApproveOnGet(t *testing.T) {
	e := newTransferEnv(t)
	v := e.request(t)

	e.clock.Advance(24*time.Hour - time.Second)
	if got, err := e.tr.Get(ctx, e.pB(t), v.ID); err != nil || got.Status != model.TransferPending {
		t.Fatalf("sebelum batas = %+v, %v", got, err)
	}
	e.clock.Advance(time.Second)
	got, err := e.tr.Get(ctx, e.pB(t), v.ID)
	if err != nil || got.Status != model.TransferCompleted {
		t.Fatalf("setelah batas = %+v, %v", got, err)
	}
	e.assertMoved(t)
}

// HP lama yang membuka app setelah batas waktu langsung tahu dirinya sudah dipindahkan.
func TestTransfer_LazyAutoApproveOnIncoming(t *testing.T) {
	e := newTransferEnv(t)
	v := e.request(t)
	e.clock.Advance(24 * time.Hour)

	in, err := e.tr.Incoming(ctx, e.pA(t))
	if err != nil || in == nil || in.ID != v.ID || in.Status != model.TransferCompleted {
		t.Fatalf("Incoming = %+v, %v", in, err)
	}
	e.assertMoved(t)
}

func TestTransfer_AutoApproveDueJob(t *testing.T) {
	e := newTransferEnv(t)
	e.request(t)

	if n, err := e.tr.AutoApproveDue(ctx); err != nil || n != 0 {
		t.Fatalf("belum waktunya: %d, %v", n, err)
	}
	e.clock.Advance(24 * time.Hour)
	if n, err := e.tr.AutoApproveDue(ctx); err != nil || n != 1 {
		t.Fatalf("AutoApproveDue = %d, %v", n, err)
	}
	e.assertMoved(t)
	if n, err := e.tr.AutoApproveDue(ctx); err != nil || n != 0 {
		t.Fatalf("kedua kali = %d, %v", n, err)
	}
}

// Tombol ditekan dua kali = permintaan yang sama. Permintaan dari HP ketiga menggantikan yang lama.
func TestTransfer_RequestIdempotentAndNewerReplaces(t *testing.T) {
	e := newTransferEnv(t)
	v := e.request(t)

	again, created, err := e.tr.Request(ctx, e.pB(t), "")
	if err != nil || created || again.ID != v.ID {
		t.Fatalf("minta lagi = %+v created=%v err=%v", again, created, err)
	}
	if n := len(e.outboxOfType(model.NotifDeviceTransferRequest)); n != 1 {
		t.Fatalf("push permintaan tidak boleh dobel, dapat %d", n)
	}

	c := e.login(t, phoneC)
	vc, created, err := e.tr.Request(ctx, e.principal(t, c.AccessToken), "")
	if err != nil || !created || vc.ID == v.ID || vc.Status != model.TransferPending {
		t.Fatalf("permintaan HP C = %+v created=%v err=%v", vc, created, err)
	}
	if vc.ToDevice.DeviceName != nil {
		t.Errorf("HP C tanpa nama, to_device.device_name = %v", *vc.ToDevice.DeviceName)
	}
	if old, err := e.tr.Get(ctx, e.pB(t), v.ID); err != nil || old.Status != model.TransferCancelled {
		t.Fatalf("permintaan HP B harus dibatalkan, dapat %+v, %v", old, err)
	}
	if in, err := e.tr.Incoming(ctx, e.pA(t)); err != nil || in == nil || in.ID != vc.ID {
		t.Fatalf("Incoming HP A harus permintaan HP C, dapat %+v, %v", in, err)
	}
	// Push untuk HP tanpa nama memakai "HP lain".
	reqs := e.outboxOfType(model.NotifDeviceTransferRequest)
	if last := reqs[len(reqs)-1]; !strings.HasPrefix(last.Payload.Body, "HP lain ingin memakai akun kamu") {
		t.Errorf("body = %q", last.Payload.Body)
	}
}

// Tidak ada HP aktif (HP lama sudah logout): tidak ada yang perlu dimintai izin.
func TestTransfer_NoActiveDeviceActivatesImmediately(t *testing.T) {
	e := newTransferEnv(t)
	if err := e.svc.Logout(ctx, e.pA(t)); err != nil {
		t.Fatal(err)
	}

	v, created, err := e.tr.Request(ctx, e.pB(t), "")
	if err != nil || !created {
		t.Fatalf("Request = created %v, %v", created, err)
	}
	if v.Status != model.TransferCompleted || v.FromDevice != nil || v.ResolvedAt == nil {
		t.Fatalf("view = %+v", v)
	}
	if !e.repo.devices[phoneB].IsActive {
		t.Fatal("HP B harus langsung aktif")
	}
	if len(e.repo.outbox) != 0 {
		t.Fatalf("tidak ada HP yang perlu diberi tahu, outbox = %d", len(e.repo.outbox))
	}
}

func TestTransfer_AlreadyActive(t *testing.T) {
	e := newTransferEnv(t)
	_, _, err := e.tr.Request(ctx, e.pA(t), "")
	assertErr(t, err, ErrAlreadyActive)
}
