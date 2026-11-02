package notifier

import (
	"testing"
	"time"
)

func TestBuildMessage_DataOnly(t *testing.T) {
	m := buildMessage("tok", Message{Data: map[string]string{"type": "sync_request"}, TTL: 10 * time.Minute})

	if m.Notification != nil {
		t.Fatalf("data message tidak boleh punya blok Notification: %+v", m.Notification)
	}
	if m.Android == nil || m.Android.Priority != "high" {
		t.Fatalf("mau prioritas high, dapat %+v", m.Android)
	}
	if m.Android.TTL == nil || *m.Android.TTL != 10*time.Minute {
		t.Fatalf("TTL mau 10 menit, dapat %v", m.Android.TTL)
	}
	if m.Data["type"] != "sync_request" {
		t.Fatalf("data hilang: %v", m.Data)
	}
}

func TestBuildMessage_VisibleNotification(t *testing.T) {
	m := buildMessage("tok", Message{Title: "Kabar obat Ibu", Body: "Ibu belum menandai obat jam 07:00."})

	if m.Notification == nil || m.Notification.Title != "Kabar obat Ibu" || m.Notification.Body == "" {
		t.Fatalf("notifikasi tampil harus punya judul dan isi: %+v", m.Notification)
	}
	if m.Android == nil || m.Android.Priority != "high" || m.Android.TTL != nil {
		t.Fatalf("tanpa TTL dari pemanggil, pakai default FCM: %+v", m.Android)
	}
}

func TestBuildMessage_AndroidChannelFromData(t *testing.T) {
	m := buildMessage("tok", Message{
		Title: "Penting: Ibu belum menandai obat 07:00", Body: "x",
		Data: map[string]string{DataKeyChannel: "family_alert_urgent", DataKeyPriority: "URGENT"},
	})
	if m.Android.Notification == nil || m.Android.Notification.ChannelID != "family_alert_urgent" {
		t.Fatalf("channel Android salah: %+v", m.Android.Notification)
	}
	if m.Android.Priority != "high" {
		t.Fatalf("prioritas high harus tetap: %+v", m.Android)
	}

	// Data message tidak punya blok notifikasi, jadi channel diabaikan.
	dm := buildMessage("tok", Message{Data: map[string]string{DataKeyChannel: "family_alert"}})
	if dm.Android.Notification != nil {
		t.Fatalf("data message tidak boleh punya AndroidNotification: %+v", dm.Android.Notification)
	}
}
