package service

import (
	"app-kita/internal/mailer"
	"app-kita/internal/model"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// HP lama hilang / di-reset: HP baru membuktikan akses ke email akun lalu pindah seketika.

func newTransferEmailEnv(t *testing.T) (*transferEnv, EmailService, *mailer.Recorder) {
	t.Helper()
	e := newTransferEnv(t)
	mail := &mailer.Recorder{}
	svc := NewEmailService(e.repo, mail, EmailConfig{
		OTPCost:      bcrypt.MinCost,
		PasswordCost: bcrypt.MinCost,
		Now:          e.clock.Now,
		Async:        func(f func()) { f() },
	})
	return e, svc, mail
}

func lastSent(t *testing.T, mail *mailer.Recorder, tag string) mailer.Message {
	t.Helper()
	sent := mail.Sent()
	if len(sent) == 0 || sent[len(sent)-1].Tag != tag {
		t.Fatalf("email terakhir harus bertag %q, terkirim: %+v", tag, sent)
	}
	return sent[len(sent)-1]
}

func TestTransferEmail_MovesImmediatelyWithoutOldPhone(t *testing.T) {
	e, svc, mail := newTransferEmailEnv(t)
	v := e.request(t)

	// Hanya HP tujuan yang boleh; HP asal mendapat 404 seperti aksi transfer lainnya.
	assertErr(t, svc.RequestTransferCode(ctx, e.pA(t), v.ID), ErrTransferNotFound)
	if err := svc.RequestTransferCode(ctx, e.pB(t), v.ID); err != nil {
		t.Fatalf("minta kode: %v", err)
	}
	msg := lastSent(t, mail, model.OTPDeviceTransfer)
	code := sixDigits.FindString(msg.Text)
	if msg.To != testEmail || code == "" {
		t.Fatalf("email kode: %+v", msg)
	}

	_, err := svc.ConfirmTransferCode(ctx, e.pB(t), v.ID, wrongCode(code))
	assertErr(t, err, ErrInvalidOTP)
	if st := e.repo.transfers[v.ID].Status; st != model.TransferPending {
		t.Fatalf("kode salah tidak boleh memindahkan akun, status %s", st)
	}

	done, err := svc.ConfirmTransferCode(ctx, e.pB(t), v.ID, code)
	if err != nil || done.Status != model.TransferCompleted || done.HasPackage {
		t.Fatalf("konfirmasi = %+v, %v", done, err)
	}
	// Sama dengan assertMoved minus teks push (template notifikasi tidak dimuat di test unit).
	if !e.repo.devices[phoneB].IsActive || e.repo.devices[phoneA].IsActive {
		t.Fatal("HP baru harus aktif, HP lama nonaktif")
	}
	assertRevoked(t, e.repo.sessions[e.principalA.SessionID], model.RevokeMoved)
	if n := len(e.outboxOfType(model.NotifSessionRevoked)); n != 1 {
		t.Fatalf("HP lama harus diberi tahu lewat satu push, ada %d", n)
	}
	if e.repo.users[e.principalB.UserID].EmailVerifiedAt == nil {
		t.Fatal("kode email yang cocok membuktikan email: harus ikut terverifikasi")
	}
	notice := lastSent(t, mail, model.EmailNoticeDeviceMoved)
	if !strings.Contains(notice.Subject, "Redmi Note 12") || !strings.Contains(notice.Text, "Lupa password") {
		t.Fatalf("pemberitahuan pindah: %+v", notice)
	}

	// Sudah selesai: tidak ada lagi yang bisa diminta.
	assertErr(t, svc.RequestTransferCode(ctx, e.pB(t), v.ID), ErrTransferNotPending)
}

func TestTransferEmail_CodeIsSeparateFromOtherPurposes(t *testing.T) {
	e, svc, mail := newTransferEmailEnv(t)
	v := e.request(t)
	if err := svc.RequestVerification(ctx, e.pB(t)); err != nil {
		t.Fatal(err)
	}
	verifyCode := sixDigits.FindString(lastSent(t, mail, model.OTPVerifyEmail).Text)

	_, err := svc.ConfirmTransferCode(ctx, e.pB(t), v.ID, verifyCode)
	assertErr(t, err, ErrInvalidOTP)
	if e.repo.devices[phoneB].IsActive {
		t.Fatal("kode verifikasi email tidak boleh bisa memindahkan akun")
	}
}

func TestTransferEmail_HTMLEscapesDeviceName(t *testing.T) {
	msg := deviceMovedEmail("<b>HP</b>\nBaru")
	if strings.Contains(msg.HTML, "<b>HP</b>") || strings.Contains(msg.Subject, "\n") {
		t.Fatalf("nama HP harus di-escape & tanpa baris baru: %+v", msg)
	}
}
