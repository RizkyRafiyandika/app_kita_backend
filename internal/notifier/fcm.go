package notifier

import (
	"context"
	"fmt"
	"strings"

	"firebase.google.com/go/v4/messaging"
)

type fcmNotifier struct {
	client *messaging.Client
}

func NewFCM(client *messaging.Client) Notifier {
	return &fcmNotifier{client: client}
}

func (n *fcmNotifier) Send(ctx context.Context, token string, msg Message) error {
	_, err := n.client.Send(ctx, buildMessage(token, msg))

	switch {
	case err == nil:
		return nil
	case messaging.IsUnregistered(err), messaging.IsSenderIDMismatch(err):
		return fmt.Errorf("%w: %v", ErrTokenGone, err)
	case messaging.IsInvalidArgument(err):
		return fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	default:
		return err
	}
}

func buildMessage(token string, msg Message) *messaging.Message {
	m := &messaging.Message{
		Token:   token,
		Data:    msg.Data,
		Android: &messaging.AndroidConfig{Priority: "high"},
	}
	if !msg.DataOnly() {
		// Seluruh push tampil dikirim sebagai data-only (title/body berada di data, tanpa blok
		// Notification) supaya Android selalu memanggil AppKitaMessagingService.onMessageReceived
		// baik di foreground maupun background untuk menampilkan floating overlay / RemoteViews custom.
		out := make(map[string]string, len(msg.Data)+3)
		for k, v := range msg.Data {
			out[k] = v
		}
		if out[DataKeyRoute] == "" {
			out[DataKeyRoute] = RouteHome
		}
		if msg.Title != "" {
			out[DataKeyTitle] = msg.Title
		}
		if msg.Body != "" {
			out[DataKeyBody] = msg.Body
		}
		m.Data = out
	}
	if occID := strings.TrimSpace(msg.Data[DataKeyOccurrenceID]); occID != "" {
		// Pesan terbaru untuk dosis yang sama (mis. dose_dismiss menimpa dose_due, atau
		// LATE_REPORT menimpa NO_REPORT) langsung menggantikan pesan lama di server FCM saat HP offline.
		m.Android.CollapseKey = "occ:" + occID
	} else if msg.Data["type"] == "observed_sync" {
		if pid := strings.TrimSpace(msg.Data["patient_id"]); pid != "" {
			m.Android.CollapseKey = "sync:" + pid
		}
	}
	if msg.TTL > 0 {
		ttl := msg.TTL
		m.Android.TTL = &ttl
	}
	return m
}
