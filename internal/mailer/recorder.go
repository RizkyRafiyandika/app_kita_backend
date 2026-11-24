package mailer

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// Recorder menyimpan email yang "dikirim" untuk test. Err != nil = setiap Send gagal.
type Recorder struct {
	mu   sync.Mutex
	sent []Message
	Err  error
}

func (r *Recorder) Provider() string { return "recorder" }

func (r *Recorder) Send(_ context.Context, msg Message) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Err != nil {
		return "", r.Err
	}
	r.sent = append(r.sent, msg)
	return uuid.NewString(), nil
}

// Sent: salinan semua email yang tercatat, urut kirim.
func (r *Recorder) Sent() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.sent...)
}
