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

func TestBuildMessage_VisibleNotificationUsesDataOnlyPayload(t *testing.T) {
	m := buildMessage("tok", Message{Title: "Kabar obat Ibu", Body: "Ibu belum menandai obat jam 07:00."})

	if m.Notification != nil || m.Android.Notification != nil {
		t.Fatalf("push tampil harus data-only agar onMessageReceived selalu jalan di Android: %+v / %+v", m.Notification, m.Android.Notification)
	}
	if m.Data[DataKeyTitle] != "Kabar obat Ibu" || m.Data[DataKeyBody] == "" {
		t.Fatalf("title/body harus masuk ke data: %v", m.Data)
	}
	if m.Android == nil || m.Android.Priority != "high" || m.Android.TTL != nil {
		t.Fatalf("tanpa TTL dari pemanggil, pakai default FCM: %+v", m.Android)
	}
}

func TestBuildMessage_AndroidChannelAndTagStayInData(t *testing.T) {
	occ := "01a0e77c-0000-7000-8000-0000000000aa"
	m := buildMessage("tok", Message{
		Title: "Penting: Ibu belum menandai obat 07:00",
		Body:  "x",
		Data:  map[string]string{DataKeyChannel: "family_alert_urgent", DataKeyPriority: "URGENT", DataKeyOccurrenceID: occ},
	})
	if m.Data[DataKeyChannel] != "family_alert_urgent" || m.Data[DataKeyOccurrenceID] != occ {
		t.Fatalf("channel dan tag occurrence_id harus tetap berada di data: %v", m.Data)
	}
	if m.Android.Notification != nil {
		t.Fatalf("AndroidNotification tidak dipakai pada mode data-only: %+v", m.Android.Notification)
	}
	if m.Android.CollapseKey != "occ:"+occ {
		t.Fatalf("CollapseKey dosis mau occ:%s, dapat %q", occ, m.Android.CollapseKey)
	}
}

func TestBuildMessage_CollapseKeyForObservedSyncAndNoneOtherwise(t *testing.T) {
	syncMsg := buildMessage("tok", Message{Data: map[string]string{"type": "observed_sync", "patient_id": "p-1"}})
	if syncMsg.Android.CollapseKey != "sync:p-1" {
		t.Fatalf("CollapseKey observed_sync mau sync:p-1, dapat %q", syncMsg.Android.CollapseKey)
	}
	plain := buildMessage("tok", Message{Title: "Halo", Body: "Isi", Data: map[string]string{"type": "link_claimed"}})
	if plain.Android.CollapseKey != "" {
		t.Fatalf("pesan non-dosis/non-sync tidak boleh memakai CollapseKey, dapat %q", plain.Android.CollapseKey)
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
	if RouteFamilyManage != "appkita://keluarga/kelola" {
		t.Fatalf("rute kelola keluarga salah: %s", RouteFamilyManage)
	}
	if got := RouteObserved("abc-123"); got != "appkita://keluarga/pantau/abc-123" {
		t.Fatalf("rute keluarga dipantau salah: %s", got)
	}
	if got := RouteObserved("a/b"); got != "appkita://keluarga/pantau/a%2Fb" {
		t.Fatalf("ID harus di-escape: %s", got)
	}
}
