package routes_test

import (
	"app-kita/internal/mailer"
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
)

var otpPattern = regexp.MustCompile(`\b\d{6}\b`)

// waitCode menunggu email ke-n (dikirim di goroutine) lalu mengambil kodenya.
func waitCode(t *testing.T, mail *mailer.Recorder, n int, tag string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sent := mail.Sent(); len(sent) >= n {
			if sent[n-1].Tag != tag {
				t.Fatalf("email ke-%d bertag %q, mau %q", n, sent[n-1].Tag, tag)
			}
			return otpPattern.FindString(sent[n-1].Text)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("email ke-%d tidak terkirim dalam 5 detik", n)
	return ""
}

// Verifikasi email lalu lupa password lewat HTTP + Postgres asli: kode dari email, sesi lama
// dicabut, login dengan password baru.
func TestRoutes_VerifyEmailThenResetPassword(t *testing.T) {
	app, mail := newAppWithMail(t)
	phone := uuid.NewString()
	email := "lupa-" + uuid.NewString()[:8] + "@example.com"

	reg := callJSON(t, app, "POST", "/api/v1/auth/register", phone, "", map[string]string{
		"email": email, "password": "Rahasia123!", "display_name": "Ibu", "app_version": "1.0.0",
	})
	tok, _ := reg.Data["access_token"].(string)
	user, _ := reg.Data["user"].(map[string]any)
	if tok == "" || user["email_verified_at"] != nil {
		t.Fatalf("register: %+v", reg)
	}

	// Belum terverifikasi: lupa password tetap 200, tapi tidak ada email.
	if r := callJSON(t, app, "POST", "/api/v1/auth/password/forgot", phone, "", map[string]string{"email": email}); r.Status != 200 {
		t.Fatalf("forgot belum verifikasi: %+v", r)
	}

	if r := callJSON(t, app, "POST", "/api/v1/auth/email/verify/request", phone, tok, nil); r.Status != 200 {
		t.Fatalf("minta kode verifikasi: %+v", r)
	}
	verifyCode := waitCode(t, mail, 1, "verify_email")
	if r := callJSON(t, app, "POST", "/api/v1/auth/email/verify/request", phone, tok, nil); r.Status != 429 || r.Code != "code_cooldown" {
		t.Fatalf("minta lagi dalam semenit: mau 429 code_cooldown, dapat %+v", r)
	}
	if r := callJSON(t, app, "POST", "/api/v1/auth/email/verify/confirm", phone, tok, map[string]string{"code": "12x456"}); r.Status != 400 || r.Code != "validation_error" {
		t.Fatalf("format kode salah: %+v", r)
	}
	if r := callJSON(t, app, "POST", "/api/v1/auth/email/verify/confirm", phone, tok, map[string]string{"code": verifyCode}); r.Status != 200 {
		t.Fatalf("konfirmasi: %+v", r)
	}
	me := callJSON(t, app, "GET", "/api/v1/me", phone, tok, nil)
	if me.Data["email_verified_at"] == nil {
		t.Fatalf("/me harus berisi email_verified_at: %+v", me)
	}
	if len(mail.Sent()) != 1 {
		t.Fatalf("forgot sebelum verifikasi tidak boleh mengirim email, terkirim %d", len(mail.Sent()))
	}

	if r := callJSON(t, app, "POST", "/api/v1/auth/password/forgot", phone, "", map[string]string{"email": email}); r.Status != 200 {
		t.Fatalf("forgot: %+v", r)
	}
	resetCode := waitCode(t, mail, 2, "reset_password")
	reset := func(code string) apiResp {
		return callJSON(t, app, "POST", "/api/v1/auth/password/reset", phone, "", map[string]string{
			"email": email, "code": code, "new_password": "PasswordBaru123",
		})
	}
	if r := reset(verifyCode); r.Status != 400 || r.Code != "invalid_code" {
		t.Fatalf("kode purpose lain: mau 400 invalid_code, dapat %+v", r)
	}
	if r := reset(resetCode); r.Status != 200 {
		t.Fatalf("reset: %+v", r)
	}
	if r := callJSON(t, app, "GET", "/api/v1/me", phone, tok, nil); r.Status != 200 {
		// JWT tetap sah sampai kedaluwarsa; route sensitif memakai requireActiveSession.
		t.Fatalf("/me: %+v", r)
	}
	if r := callJSON(t, app, "POST", "/api/v1/auth/email/verify/request", phone, tok, nil); r.Status != 401 || r.Code != "session_password_changed" {
		t.Fatalf("sesi lama harus dicabut: mau 401 session_password_changed, dapat %+v", r)
	}

	login := func(password string) apiResp {
		return callJSON(t, app, "POST", "/api/v1/auth/login", phone, "", map[string]string{
			"identifier": email, "password": password, "app_version": "1.0.0",
		})
	}
	if r := login("Rahasia123!"); r.Status != 401 {
		t.Fatalf("password lama harus ditolak: %+v", r)
	}
	if r := login("PasswordBaru123"); r.Status != 200 || r.Data["device_active"] != true {
		t.Fatalf("login password baru di HP yang sama: %+v", r)
	}
}
