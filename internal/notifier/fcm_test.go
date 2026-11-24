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

func TestBuildMessage_TagFromOccurrenceID(t *testing.T) {
	occ := "01a0e77c-0000-7000-8000-0000000000aa"
	noReport := buildMessage("tok", Message{Title: "Belum ada kabar", Body: "x",
		Data: map[string]string{"type": "NO_REPORT", DataKeyOccurrenceID: occ}})
	late := buildMessage("tok", Message{Title: "Kabar susulan", Body: "x",
		Data: map[string]string{"type": "LATE_REPORT", DataKeyOccurrenceID: occ, DataKeyChannel: "family_alert"}})

	// Tanpa channel pun tag tetap dipasang: kabar susulan harus menimpa kabar sebelumnya.
	if noReport.Android.Notification == nil || noReport.Android.Notification.Tag != occ {
		t.Fatalf("tag NO_REPORT harus occurrence_id: %+v", noReport.Android.Notification)
	}
	if late.Android.Notification.Tag != occ || late.Android.Notification.ChannelID != "family_alert" {
		t.Fatalf("LATE_REPORT harus punya tag yang sama dan channel tetap: %+v", late.Android.Notification)
	}

	// Notifikasi di luar dosis tidak punya tag: tiap kabar tampil sendiri.
	other := buildMessage("tok", Message{Title: "Kode diklaim", Body: "x", Data: map[string]string{"type": "link_claimed"}})
	if other.Android.Notification != nil {
		t.Fatalf("tanpa occurrence_id dan channel, AndroidNotification tidak perlu: %+v", other.Android.Notification)
	}

	// Data message tidak tampil, jadi tag diabaikan.
	dm := buildMessage("tok", Message{Data: map[string]string{DataKeyOccurrenceID: occ}})
	if dm.Android.Notification != nil {
		t.Fatalf("data message tidak boleh punya AndroidNotification: %+v", dm.Android.Notification)
	}
}

func TestBuildMessage_VisibleWithoutRouteOpensHome(t *testing.T) {
	data := map[string]string{"type": "link_claimed"}
	m := buildMessage("tok", Message{Title: "Kabar", Body: "x", Data: data})

	if m.Data[DataKeyRoute] != RouteHome {
		t.Fatalf("notifikasi tampil tanpa rute harus ke Beranda: %v", m.Data)
	}
	if m.Data["type"] != "link_claimed" {
		t.Fatalf("data lain harus tetap: %v", m.Data)
	}
	if _, ok := data[DataKeyRoute]; ok {
		t.Fatalf("map pemanggil tidak boleh diubah: %v", data)
	}
	if nilData := buildMessage("tok", Message{Title: "Kabar", Body: "x"}); nilData.Data[DataKeyRoute] != RouteHome {
		t.Fatalf("data kosong pun dapat rute: %v", nilData.Data)
	}
}

func TestBuildMessage_KeepsRouteAndSkipsDataOnly(t *testing.T) {
	route := RouteObserved("01a0e77c-0000-7000-8000-000000000001")
	m := buildMessage("tok", Message{Title: "Kabar", Body: "x", Data: map[string]string{DataKeyRoute: route}})
	if m.Data[DataKeyRoute] != route {
		t.Fatalf("rute dari pengirim harus dipakai: %v", m.Data)
	}

	dm := buildMessage("tok", Message{Data: map[string]string{"type": "sync_request"}})
	if _, ok := dm.Data[DataKeyRoute]; ok {
		t.Fatalf("data message (tidak tampil) tidak butuh rute: %v", dm.Data)
	}
}

func TestRouteObserved(t *testing.T) {
	if got := RouteObserved("abc-123"); got != "appkita://keluarga/pantau/abc-123" {
		t.Fatalf("rute keluarga dipantau salah: %s", got)
	}
	if got := RouteObserved("a/b"); got != "appkita://keluarga/pantau/a%2Fb" {
		t.Fatalf("ID harus di-escape: %s", got)
	}
}
