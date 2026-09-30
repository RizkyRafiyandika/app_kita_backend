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
	_, err := n.client.Send(ctx, &messaging.Message{
		// Token = registration token dari onNewToken di Android. SDK menandainya deprecated demi
		// Fid (Firebase Installation ID), tapi itu identitas lain: pindah ke Fid butuh klien
		// mengirim FID, bukan sekadar ganti nama field.
		//lint:ignore SA1019 Token masih didukung FCM; migrasi ke Fid menunggu perubahan klien
		Token: token,
		Notification: &messaging.Notification{
			Title: msg.Title,
			Body:  msg.Body,
		},
		Data: msg.Data,
		// Prioritas tinggi supaya tetap dikirim saat HP dalam mode Doze.
		Android: &messaging.AndroidConfig{Priority: "high"},
	})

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
