package mailer

import (
	"context"
	"fmt"

	"github.com/resend/resend-go/v4"
)

type Resend struct {
	client  *resend.Client
	from    string
	replyTo string
}

// NewResend: from boleh berbentuk "App Kita <noreply@domain>". Sebelum domain diverifikasi di
// Resend, pakai onboarding@resend.dev (hanya bisa mengirim ke email pemilik akun Resend).
func NewResend(apiKey, from, replyTo string) *Resend {
	return &Resend{client: resend.NewClient(apiKey), from: from, replyTo: replyTo}
}

func (r *Resend) Provider() string { return "resend" }

func (r *Resend) Send(ctx context.Context, msg Message) (string, error) {
	req := &resend.SendEmailRequest{
		From:    r.from,
		To:      []string{msg.To},
		Subject: msg.Subject,
		Html:    msg.HTML,
		Text:    msg.Text,
		ReplyTo: r.replyTo,
	}
	if msg.Tag != "" {
		req.Tags = []resend.Tag{{Name: "purpose", Value: msg.Tag}}
	}
	sent, err := r.client.Emails.SendWithContext(ctx, req)
	if err != nil {
		return "", fmt.Errorf("resend: %w", err)
	}
	return sent.Id, nil
}
