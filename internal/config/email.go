package config

import (
	"app-kita/internal/mailer"
	"log"
	"log/slog"
)

// LoadMailer memilih penyedia email dari EMAIL_PROVIDER:
//   - resend: butuh EMAIL_API_KEY dan EMAIL_FROM; EMAIL_REPLY_TO opsional.
//   - log (bawaan kalau kosong): tidak mengirim, isi email dicetak ke log. Hanya untuk dev.
//
// Konfigurasi resend yang tidak lengkap menghentikan server saat start, bukan saat pengguna
// pertama kali minta kode.
func LoadMailer() mailer.Mailer {
	switch provider := getEnv("EMAIL_PROVIDER", "log"); provider {
	case "resend":
		key, from := getEnv("EMAIL_API_KEY", ""), getEnv("EMAIL_FROM", "")
		if key == "" || from == "" {
			log.Fatal("email: EMAIL_PROVIDER=resend butuh EMAIL_API_KEY dan EMAIL_FROM")
		}
		return mailer.NewResend(key, from, getEnv("EMAIL_REPLY_TO", ""))
	case "log":
		slog.Warn("email: EMAIL_PROVIDER=log, email (termasuk kode OTP) hanya dicetak ke log; jangan dipakai di server")
		return mailer.NewLog()
	default:
		log.Fatalf("email: EMAIL_PROVIDER tidak dikenal: %q (resend | log)", provider)
		return nil
	}
}
