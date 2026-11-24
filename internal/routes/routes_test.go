package routes_test

import (
	"app-kita/internal/config"
	"app-kita/internal/mailer"
	"app-kita/internal/notifier"
	"app-kita/internal/ratelimit"
	"app-kita/internal/routes"
	"app-kita/internal/testdb"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

type nopNotifier struct{}

func (nopNotifier) Send(context.Context, string, notifier.Message) error { return nil }

func newApp(t *testing.T) *fiber.App {
	app, _ := newAppWithMail(t)
	return app
}

// newAppWithMail: sama dengan newApp, plus perekam email untuk membaca kode OTP yang "dikirim".
func newAppWithMail(t *testing.T) (*fiber.App, *mailer.Recorder) {
	t.Helper()
	db := testdb.Open(t) // route admin/metrics benar-benar membaca DB
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	app := fiber.New()
	mail := &mailer.Recorder{}
	routes.SetupRoutes(app, db, nopNotifier{}, mail, config.JWTConfig{Key: key, Issuer: "t", Audience: "t"}, ratelimit.NewMemory())
	return app, mail
}

func call(t *testing.T, app *fiber.App, method, path string, headers map[string]string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	body, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &parsed)
	return resp.StatusCode, parsed.Code
}

// L14: endpoint admin tidak ikut diwajibkan X-Device-ID, tapi tetap dijaga X-Admin-Key.
func TestRoutes_AdminWithoutDeviceHeader(t *testing.T) {
	t.Setenv("ADMIN_API_KEY", "rahasia-admin")
	app := newApp(t)

	if status, code := call(t, app, "GET", "/api/v1/admin/metrics", nil); status != 403 || code != "admin_forbidden" {
		t.Fatalf("tanpa kunci: mau 403 admin_forbidden, dapat %d %s", status, code)
	}
	for _, path := range []string{"/api/v1/admin/metrics", "/api/v1/admin/reliability"} {
		if status, _ := call(t, app, "GET", path, map[string]string{"X-Admin-Key": "rahasia-admin"}); status != 200 {
			t.Fatalf("%s dengan kunci benar tanpa X-Device-ID: mau 200, dapat %d", path, status)
		}
	}
}

func TestRoutes_DeviceHeaderStillRequiredElsewhere(t *testing.T) {
	app := newApp(t)
	if status, code := call(t, app, "GET", "/api/v1/me", nil); status != 400 || code != "validation_error" {
		t.Fatalf("tanpa X-Device-ID: mau 400, dapat %d %s", status, code)
	}
	// Route manage memakai middleware per route: tanpa token -> 401, bukan lolos.
	hdr := map[string]string{"X-Device-ID": "0192b3c4-aaaa-7000-8000-00000000000a"}
	for _, path := range []string{"/api/v1/proposals/pending", "/api/v1/observed"} {
		if status, code := call(t, app, "GET", path, hdr); status != 401 || code != "token_missing" {
			t.Fatalf("%s tanpa token: mau 401 token_missing, dapat %d %s", path, status, code)
		}
	}
}

// L11: endpoint uji coba FCM mati kecuali ENABLE_DEBUG_ENDPOINTS=true.
func TestRoutes_DebugEndpointsOffByDefault(t *testing.T) {
	app := newApp(t)
	if status, _ := call(t, app, "POST", "/api/send-notification", nil); status != 404 {
		t.Fatalf("mau 404 saat debug mati, dapat %d", status)
	}
	if status, _ := call(t, app, "GET", "/healthz", nil); status != 200 {
		t.Fatalf("/healthz mau 200, dapat %d", status)
	}
}
