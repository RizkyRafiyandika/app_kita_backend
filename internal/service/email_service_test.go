package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/mailer"
	"app-kita/internal/model"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type emailEnv struct {
	*testEnv
	email EmailService
	mail  *mailer.Recorder
}

func newEmailEnv(t *testing.T) *emailEnv {
	t.Helper()
	e := newTestAuth(t)
	mail := &mailer.Recorder{}
	svc := NewEmailService(e.repo, mail, EmailConfig{
		OTPCost:      bcrypt.MinCost,
		PasswordCost: bcrypt.MinCost,
		Now:          e.clock.Now,
		Async:        func(f func()) { f() }, // kirim langsung supaya email bisa diperiksa
	})
	return &emailEnv{testEnv: e, email: svc, mail: mail}
}

var sixDigits = regexp.MustCompile(`\b\d{6}\b`)

// lastCode: kode di email terakhir, sekalian memastikan email itu untuk purpose yang benar.
func (e *emailEnv) lastCode(t *testing.T, purpose string) string {
	t.Helper()
	sent := e.mail.Sent()
	if len(sent) == 0 {
		t.Fatal("belum ada email terkirim")
	}
	msg := sent[len(sent)-1]
	if msg.To != testEmail || msg.Tag != purpose {
		t.Fatalf("email terakhir ke %q tag %q, mau ke %q tag %q", msg.To, msg.Tag, testEmail, purpose)
	}
	code := sixDigits.FindString(msg.Text)
	if code == "" || !strings.Contains(msg.Subject, code) || !strings.Contains(msg.HTML, code) {
		t.Fatalf("kode tidak ditemukan di subject/teks/HTML: %+v", msg)
	}
	return code
}

// verifiedUser: daftar di phoneA lalu verifikasi email.
func (e *emailEnv) verifiedUser(t *testing.T) (*model.AuthResponse, authn.Principal) {
	t.Helper()
	resp := e.register(t, phoneA)
	p := e.principal(t, resp.AccessToken)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatalf("minta kode: %v", err)
	}
	if err := e.email.ConfirmVerification(ctx, p, e.lastCode(t, model.OTPVerifyEmail)); err != nil {
		t.Fatalf("konfirmasi: %v", err)
	}
	e.clock.Advance(otpCooldown + time.Second)
	return resp, p
}

func (e *emailEnv) user(t *testing.T) *model.User {
	t.Helper()
	u, err := e.repo.FindUserByEmail(ctx, testEmail)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// wrongCode: kode 6 digit yang pasti beda dengan code.
func wrongCode(code string) string {
	if code[0] == '9' {
		return "0" + code[1:]
	}
	return string(code[0]+1) + code[1:]
}

func TestEmail_VerifyFlow(t *testing.T) {
	e := newEmailEnv(t)
	resp := e.register(t, phoneA)
	if resp.User.EmailVerifiedAt != nil {
		t.Fatal("email baru daftar belum boleh terverifikasi")
	}
	p := e.principal(t, resp.AccessToken)

	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	code := e.lastCode(t, model.OTPVerifyEmail)
	for _, otp := range e.repo.otps {
		if otp.CodeHash == code || strings.Contains(otp.CodeHash, code) {
			t.Fatal("kode tidak boleh tersimpan apa adanya")
		}
	}
	if err := e.email.ConfirmVerification(ctx, p, code); err != nil {
		t.Fatalf("konfirmasi: %v", err)
	}
	if e.user(t).EmailVerifiedAt == nil {
		t.Fatal("email harus terverifikasi")
	}
	// Respons pertama hilang di jalan, klien mengirim ulang: tetap sukses.
	if err := e.email.ConfirmVerification(ctx, p, code); err != nil {
		t.Fatalf("konfirmasi ulang harus idempoten: %v", err)
	}
	assertErr(t, e.email.RequestVerification(ctx, p), ErrEmailAlreadyVerified)

	if len(e.repo.emails) != 1 || e.repo.emails[0].Status != model.EmailSent || e.repo.emails[0].ProviderMessageID == nil {
		t.Fatalf("jejak pengiriman: %+v", e.repo.emails)
	}
}

func TestEmail_FiveWrongGuessesKillTheCode(t *testing.T) {
	e := newEmailEnv(t)
	p := e.principal(t, e.register(t, phoneA).AccessToken)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	code := e.lastCode(t, model.OTPVerifyEmail)
	for i := 0; i < otpMaxAttempts; i++ {
		assertErr(t, e.email.ConfirmVerification(ctx, p, wrongCode(code)), ErrInvalidOTP)
	}
	assertErr(t, e.email.ConfirmVerification(ctx, p, code), ErrInvalidOTP)
	if e.user(t).EmailVerifiedAt != nil {
		t.Fatal("kode yang sudah hangus tidak boleh memverifikasi")
	}
}

func TestEmail_ExpiredCode(t *testing.T) {
	e := newEmailEnv(t)
	p := e.principal(t, e.register(t, phoneA).AccessToken)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	code := e.lastCode(t, model.OTPVerifyEmail)
	e.clock.Advance(otpTTL)
	assertErr(t, e.email.ConfirmVerification(ctx, p, code), ErrInvalidOTP)
}

func TestEmail_CooldownAndNewCodeReplacesOld(t *testing.T) {
	e := newEmailEnv(t)
	p := e.principal(t, e.register(t, phoneA).AccessToken)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	first := e.lastCode(t, model.OTPVerifyEmail)
	assertErr(t, e.email.RequestVerification(ctx, p), ErrOTPCooldown)

	e.clock.Advance(otpCooldown)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatalf("setelah jeda: %v", err)
	}
	second := e.lastCode(t, model.OTPVerifyEmail)
	if first != second {
		assertErr(t, e.email.ConfirmVerification(ctx, p, first), ErrInvalidOTP)
	}
	if err := e.email.ConfirmVerification(ctx, p, second); err != nil {
		t.Fatalf("kode terbaru harus berlaku: %v", err)
	}
}

func TestEmail_HourlyLimit(t *testing.T) {
	e := newEmailEnv(t)
	p := e.principal(t, e.register(t, phoneA).AccessToken)
	for i := 0; i < otpHourlyLimit; i++ {
		if err := e.email.RequestVerification(ctx, p); err != nil {
			t.Fatalf("kode ke-%d: %v", i+1, err)
		}
		e.clock.Advance(otpCooldown)
	}
	assertErr(t, e.email.RequestVerification(ctx, p), ErrOTPCooldown)
	e.clock.Advance(time.Hour)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatalf("setelah sejam: %v", err)
	}
}

func TestEmail_CodeFormat(t *testing.T) {
	for raw, want := range map[string]string{"123456": "123456", " 123 456 ": "123456", "000001": "000001"} {
		if got, err := normalizeOTP(raw); err != nil || got != want {
			t.Fatalf("normalizeOTP(%q) = %q, %v; mau %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "12345", "1234567", "12ab56", "١٢٣٤٥٦"} {
		if _, err := normalizeOTP(raw); !errors.Is(err, ErrValidation) {
			t.Fatalf("normalizeOTP(%q) harus ErrValidation, dapat %v", raw, err)
		}
	}
}

func TestEmail_SendFailureIsRecorded(t *testing.T) {
	e := newEmailEnv(t)
	e.mail.Err = errors.New("resend mati")
	p := e.principal(t, e.register(t, phoneA).AccessToken)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatalf("gagal kirim tidak boleh menggagalkan request: %v", err)
	}
	if len(e.repo.emails) != 1 || e.repo.emails[0].Status != model.EmailFailed || e.repo.emails[0].Error == nil {
		t.Fatalf("kegagalan harus tercatat: %+v", e.repo.emails)
	}
}

func TestForgot_SilentForUnknownOrUnverifiedEmail(t *testing.T) {
	e := newEmailEnv(t)
	if err := e.email.ForgotPassword(ctx, "tidak.ada@example.com"); err != nil {
		t.Fatalf("email tidak terdaftar harus tetap sukses: %v", err)
	}
	e.register(t, phoneA)
	if err := e.email.ForgotPassword(ctx, testEmail); err != nil {
		t.Fatalf("email belum terverifikasi harus tetap sukses: %v", err)
	}
	if n := len(e.mail.Sent()); n != 0 {
		t.Fatalf("tidak boleh ada email terkirim, ada %d", n)
	}
	assertErr(t, e.email.ForgotPassword(ctx, "bukan-email"), ErrValidation)
}

func TestForgot_ResetPasswordRevokesAllSessions(t *testing.T) {
	e := newEmailEnv(t)
	resp, _ := e.verifiedUser(t)

	if err := e.email.ForgotPassword(ctx, "  BUDI@example.com "); err != nil {
		t.Fatal(err)
	}
	code := e.lastCode(t, model.OTPResetPassword)
	// Kedua kali dalam semenit: diam, tanpa email baru.
	if err := e.email.ForgotPassword(ctx, testEmail); err != nil {
		t.Fatal(err)
	}
	if n := len(e.mail.Sent()); n != 2 { // verifikasi + reset
		t.Fatalf("jeda kirim harus berlaku diam-diam, email terkirim %d", n)
	}

	reset := func(code, password string) error {
		return e.email.ResetPassword(ctx, &model.ResetPasswordRequest{Email: testEmail, Code: code, NewPassword: password})
	}
	assertErr(t, reset(code, "pendek"), ErrValidation)
	assertErr(t, reset(wrongCode(code), "passwordBaru123"), ErrInvalidOTP)
	if err := reset(code, "passwordBaru123"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	assertErr(t, reset(code, "passwordLain123"), ErrInvalidOTP) // sekali pakai

	assertRevoked(t, e.session(t, resp.AccessToken), model.RevokePasswordReset)
	_, err := e.refresh(resp.RefreshToken, phoneA)
	assertErr(t, err, authn.ErrSessionPasswordChanged)
	if !e.repo.devices[phoneA].IsActive {
		t.Fatal("reset tidak boleh melepas HP aktif: login di HP lain tetap harus lewat pindah HP")
	}

	_, err = e.svc.Login(ctx, phoneA, &model.LoginRequest{Email: testEmail, Password: testPassword})
	assertErr(t, err, ErrInvalidCredentials)
	if _, err := e.svc.Login(ctx, phoneA, &model.LoginRequest{Email: testEmail, Password: "passwordBaru123"}); err != nil {
		t.Fatalf("login dengan password baru: %v", err)
	}
}

func TestReset_CodeIsBoundToPurposeAndEmail(t *testing.T) {
	e := newEmailEnv(t)
	_, p := e.verifiedUser(t)

	// Kode verifikasi (purpose lain) tidak bisa dipakai untuk reset.
	e.repo.users[p.UserID].EmailVerifiedAt = nil
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	verifyCode := e.lastCode(t, model.OTPVerifyEmail)
	now := e.clock.Now()
	e.repo.users[p.UserID].EmailVerifiedAt = &now
	assertErr(t, e.email.ResetPassword(ctx, &model.ResetPasswordRequest{
		Email: testEmail, Code: verifyCode, NewPassword: "passwordBaru123"}), ErrInvalidOTP)

	// Email tidak terdaftar: pesan sama dengan kode salah.
	assertErr(t, e.email.ResetPassword(ctx, &model.ResetPasswordRequest{
		Email: "tidak.ada@example.com", Code: "123456", NewPassword: "passwordBaru123"}), ErrInvalidOTP)
}

func TestEmail_PurgeOldCodes(t *testing.T) {
	e := newEmailEnv(t)
	p := e.principal(t, e.register(t, phoneA).AccessToken)
	if err := e.email.RequestVerification(ctx, p); err != nil {
		t.Fatal(err)
	}
	if n, err := e.email.PurgeExpiredOTPs(ctx); err != nil || n != 0 {
		t.Fatalf("kode baru tidak boleh terhapus: %d, %v", n, err)
	}
	e.clock.Advance(otpRetention + time.Minute)
	if n, err := e.email.PurgeExpiredOTPs(ctx); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v; mau 1", n, err)
	}
}
