package service

import (
	"app-kita/internal/mailer"
	"app-kita/internal/model"
	"fmt"
	"html"
	"strings"
)

// otpEmail menyusun email kode OTP. Kode hanya berisi angka, jadi aman disisipkan langsung ke HTML.
func otpEmail(purpose, code string) mailer.Message {
	subject, intro := "Kode verifikasi email App Kita", "Masukkan kode ini di App Kita untuk memastikan email ini milikmu."
	switch purpose {
	case model.OTPResetPassword:
		subject, intro = "Kode reset password App Kita", "Masukkan kode ini di App Kita untuk membuat password baru."
	case model.OTPDeviceTransfer:
		subject, intro = "Kode pindah HP App Kita", "Masukkan kode ini di HP baru untuk memindahkan akun tanpa "+
			"persetujuan HP lama. Daftar obat di HP lama tidak ikut pindah."
	}
	minutes := int(otpTTL.Minutes())
	warning := "Jangan berikan kode ini ke siapa pun, termasuk yang mengaku dari App Kita. " +
		"Kalau kamu tidak memintanya, abaikan email ini."

	text := fmt.Sprintf("%s:\n\n%s\n\nBerlaku %d menit. %s\n\n%s\n", subject, code, minutes, intro, warning)
	html := fmt.Sprintf(`<div style="font-family:Arial,sans-serif;max-width:480px;margin:auto;color:#1f2937">
<p style="font-size:16px">%s:</p>
<p style="font-size:32px;font-weight:bold;letter-spacing:8px;margin:16px 0">%s</p>
<p style="font-size:14px">Berlaku %d menit. %s</p>
<p style="font-size:12px;color:#6b7280">%s</p>
</div>`, subject, code, minutes, intro, warning)

	return mailer.Message{
		Subject: fmt.Sprintf("%s: %s", subject, code),
		Text:    text,
		HTML:    html,
		Tag:     purpose,
	}
}

// deviceMovedEmail: pemberitahuan setelah akun dipindahkan lewat kode email. Nama HP dikirim app,
// jadi di-escape sebelum masuk HTML.
func deviceMovedEmail(device string) mailer.Message {
	device = strings.Join(strings.Fields(device), " ") // tanpa baris baru di subject
	subject := "Akun App Kita kamu dipindahkan ke " + device
	body := fmt.Sprintf("Akun App Kita kamu sekarang aktif di %s. Akun dipindahkan dengan kode dari email ini, "+
		"tanpa persetujuan HP lama, dan pengingat di HP lama sudah dihentikan.", device)
	warning := "Kalau bukan kamu yang memindahkannya, segera buat password baru lewat \"Lupa password?\" di " +
		"App Kita, lalu masuk dan pindahkan akun kembali ke HP-mu."

	htmlBody := fmt.Sprintf(`<div style="font-family:Arial,sans-serif;max-width:480px;margin:auto;color:#1f2937">
<p style="font-size:16px;font-weight:bold">%s</p>
<p style="font-size:14px">%s</p>
<p style="font-size:14px;color:#b45309">%s</p>
</div>`, html.EscapeString(subject), html.EscapeString(body), html.EscapeString(warning))

	return mailer.Message{
		Subject: subject,
		Text:    body + "\n\n" + warning + "\n",
		HTML:    htmlBody,
		Tag:     model.EmailNoticeDeviceMoved,
	}
}
