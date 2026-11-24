// Package mailer mengirim email keluar lewat penyedia (Resend). Service hanya mengenal interface
// Mailer, jadi penyedia bisa ditukar lewat EMAIL_PROVIDER tanpa menyentuh logika bisnis.
package mailer

import "context"

type Message struct {
	To      string
	Subject string
	HTML    string
	Text    string
	// Tag: label untuk dicocokkan di dashboard/webhook penyedia, mis. "verify_email".
	Tag string
}

type Mailer interface {
	// Send mengembalikan ID pesan dari penyedia, untuk dicocokkan dengan webhook status pengiriman.
	Send(ctx context.Context, msg Message) (string, error)
	// Provider: nama penyedia untuk email_messages.provider.
	Provider() string
}
