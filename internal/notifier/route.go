package notifier

import "net/url"

// Rute = tujuan app saat notifikasi diketuk, dikirim di data FCM "route" (deep link appkita://).
// Kontraknya sama dengan DeepLink di app; nilai yang tidak dikenal app dibuka di Beranda.
// Daftar lengkap: docs/notification.md §6.
const (
	DataKeyRoute = "route"

	RouteHome           = "appkita://home"
	RouteFamily         = "appkita://keluarga"
	RouteFamilyManage   = "appkita://keluarga/kelola"
	RouteDeviceTransfer = "appkita://pindah-hp"
)

// RouteObserved: status harian Patient yang dipantau (sisi Observer).
func RouteObserved(patientID string) string {
	return "appkita://keluarga/pantau/" + url.PathEscape(patientID)
}

// withRoute: salinan data dengan rute; map milik pemanggil tidak diubah.
func withRoute(data map[string]string, route string) map[string]string {
	out := make(map[string]string, len(data)+1)
	for k, v := range data {
		out[k] = v
	}
	out[DataKeyRoute] = route
	return out
}
