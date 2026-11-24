package notifier

import (
	"context"
	"fmt"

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
		// Setiap notifikasi tampil punya tujuan saat diketuk; belum diisi pengirim → Beranda.
		if msg.Data[DataKeyRoute] == "" {
			m.Data = withRoute(msg.Data, RouteHome)
		}
		m.Notification = &messaging.Notification{Title: msg.Title, Body: msg.Body}
		// Saat app di latar, sistem yang menampilkan notifikasi, jadi channel dan tag harus ikut
		// di payload. Tag yang sama menimpa notifikasi lama (notification.md §6).
		an := &messaging.AndroidNotification{
			ChannelID: msg.Data[DataKeyChannel],
			Tag:       msg.Data[DataKeyOccurrenceID],
		}
		if an.ChannelID != "" || an.Tag != "" {
			m.Android.Notification = an
		}
	}
	if msg.TTL > 0 {
		ttl := msg.TTL
		m.Android.TTL = &ttl
	}
	return m
}
