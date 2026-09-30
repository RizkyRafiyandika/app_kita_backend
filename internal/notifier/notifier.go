package notifier

import (
	"context"
	"errors"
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
}

// Notifier menyembunyikan FCM dari service supaya service bisa dites tanpa Firebase.
type Notifier interface {
	Send(ctx context.Context, token string, msg Message) error
}
