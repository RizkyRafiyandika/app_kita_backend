package notifier

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrTokenGone: token sudah tidak berlaku (app di-uninstall, token dirotasi, atau
	// milik project Firebase lain). Pemanggil wajib berhenti memakai token ini.
	ErrTokenGone = errors.New("token FCM sudah tidak berlaku")

	// ErrInvalidArgument: FCM menolak token atau isi pesan karena formatnya salah.
	// Token TIDAK otomatis dianggap mati, karena penyebabnya bisa juga payload.
	ErrInvalidArgument = errors.New("token atau isi notifikasi tidak valid")
)

type Message struct {
	Title string
	Body  string
	Data  map[string]string
	// TTL > 0: FCM membuang pesan kalau HP tidak terjangkau selama itu. 0 = default FCM (4 minggu).
	TTL time.Duration
}

// DataOnly: tanpa judul dan isi, pesan dikirim sebagai data message (tidak tampil di HP).
func (m Message) DataOnly() bool { return m.Title == "" && m.Body == "" }

// Notifier menyembunyikan FCM dari service supaya service bisa dites tanpa Firebase.
type Notifier interface {
	Send(ctx context.Context, token string, msg Message) error
}
