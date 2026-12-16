package notifier

import (
	"context"
	"errors"
	"sync"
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
	DataKeyTitle    = "title"
	DataKeyBody     = "body"
	DataKeyChannel  = "channel"
	DataKeyPriority = "priority"
	// DataKeyOccurrenceID juga menjadi tag notifikasi Android: kabar baru tentang dosis yang sama
	// (LATE_REPORT setelah NO_REPORT) menggantikan kabar lama, tidak menumpuk.
	DataKeyOccurrenceID = "occurrence_id"

	// Metadata dialog foreground yang dikendalikan penuh dari BE (tanpa konstanta teks di klien).
	DataKeyDialog       = "dialog"
	DataKeyDialogMode   = "dialog_mode"
	DataKeyDialogBadge  = "dialog_badge"
	DataKeyDialogTone   = "dialog_tone"
	DataKeyDialogIcon   = "dialog_icon"
	DataKeyDialogAction = "dialog_action"
	DataKeyDedupeKey    = "dedupe_key"
	DataKeyRefresh      = "refresh"

	DialogModeInfo             = "info"
	DialogModeLinkApproval     = "link_approval"
	DialogModeProposalDecision = "proposal_decision"
)

func (m Message) DataOnly() bool { return m.Title == "" && m.Body == "" }

type Notifier interface {
	Send(ctx context.Context, token string, msg Message) error
}

var (
	outboxWakeMu sync.RWMutex
	outboxWakeFn func()
)

// SetOutboxWake mendaftarkan callback untuk membangunkan OutboxWorker begitu transaksi DB commit.
func SetOutboxWake(fn func()) {
	outboxWakeMu.Lock()
	outboxWakeFn = fn
	outboxWakeMu.Unlock()
}

// WakeOutbox membangunkan OutboxWorker bila terdaftar, supaya push keluar segera tanpa menunggu tick.
func WakeOutbox() {
	outboxWakeMu.RLock()
	fn := outboxWakeFn
	outboxWakeMu.RUnlock()
	if fn != nil {
		fn()
	}
}
