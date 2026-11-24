package notifier

import (
	"context"
	"errors"
	"time"
)

var (
	ErrTokenGone       = errors.New("token FCM sudah tidak berlaku")
	ErrInvalidArgument = errors.New("token atau isi notifikasi tidak valid")
)

type Message struct {
	Title string
	Body  string
	Data  map[string]string
	TTL   time.Duration
}

const (
	DataKeyChannel  = "channel"
	DataKeyPriority = "priority"
	// DataKeyOccurrenceID juga menjadi tag notifikasi Android: kabar baru tentang dosis yang sama
	// (LATE_REPORT setelah NO_REPORT) menggantikan kabar lama, tidak menumpuk.
	DataKeyOccurrenceID = "occurrence_id"
)

func (m Message) DataOnly() bool { return m.Title == "" && m.Body == "" }

type Notifier interface {
	Send(ctx context.Context, token string, msg Message) error
}
