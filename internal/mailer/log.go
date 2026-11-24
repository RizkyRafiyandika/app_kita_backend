package mailer

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
)

// Log tidak mengirim apa pun: isi email (termasuk kode OTP) dicetak ke log. Hanya untuk mesin dev
// tanpa API key; jangan pernah dipakai di server.
type Log struct{}

func NewLog() Log { return Log{} }

func (Log) Provider() string { return "log" }

func (Log) Send(_ context.Context, msg Message) (string, error) {
	slog.Info("email (tidak dikirim, EMAIL_PROVIDER=log)", "to", msg.To, "subject", msg.Subject, "text", msg.Text)
	return uuid.NewString(), nil
}
