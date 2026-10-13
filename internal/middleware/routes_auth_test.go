package middleware

import (
	"app-kita/internal/ratelimit"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Test di bawah ini meniru susunan middleware route auth ber-login di routes.go:
//
//	auth.Post("/logout", requireAuth, LimitByUser(limiter, "logout", rule), handler)
//
// Tujuannya memastikan RANGKAIAN-nya aman: identitas diverifikasi dulu, lalu dibatasi per user,
// baru handler. requireAuth diwakili stubVerifier (UserID "u1") supaya tidak perlu JWT/DB asli.

// buildLogoutRoute merakit rantai yang sama dengan routes.go untuk /logout.
func buildLogoutRoute(limiter ratelimit.Limiter, rule ratelimit.Rule) *fiber.App {
	app := fiber.New()
	requireAuth := RequireAuth(&stubVerifier{}) // selalu lolos sbg user "u1"
	app.Post("/logout",
		requireAuth,
		LimitByUser(limiter, "logout", rule),
		func(c fiber.Ctx) error { return c.SendString("logged out") },
	)
	return app
}

func postLogout(t *testing.T, app *fiber.App, bearer string) *result {
	t.Helper()
	req := httptest.NewRequest(fiber.MethodPost, "/logout", nil)
	if bearer != "" {
		req.Header.Set(fiber.HeaderAuthorization, bearer)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return &result{status: resp.StatusCode, body: string(body)}
}

// Tanpa Bearer token, requireAuth harus menolak 401 SEBELUM limiter/handler jalan.
func TestAuthRoute_NoToken_401BeforeLimiter(t *testing.T) {
	app := buildLogoutRoute(ratelimit.NewMemory(), ratelimit.RuleFromWindow(20, time.Minute))
	r := postLogout(t, app, "")
	if r.status != fiber.StatusUnauthorized {
		t.Fatalf("tanpa token: status %d, mau 401", r.status)
	}
}

// Dengan token sah, request lolos sampai handler.
func TestAuthRoute_ValidToken_ReachesHandler(t *testing.T) {
	app := buildLogoutRoute(ratelimit.NewMemory(), ratelimit.RuleFromWindow(20, time.Minute))
	r := postLogout(t, app, "Bearer apa-saja") // stubVerifier mengabaikan isi token
	if r.status != 200 {
		t.Fatalf("token sah: status %d, mau 200", r.status)
	}
	if r.body != "logged out" {
		t.Fatalf("body = %q, mau handler jalan", r.body)
	}
}

// Melewati kapasitas per user -> 429. Membuktikan LimitByUser benar-benar aktif di rantai.
func TestAuthRoute_ExceedsPerUserCap_429(t *testing.T) {
	app := buildLogoutRoute(ratelimit.NewMemory(), ratelimit.RuleFromWindow(2, time.Minute)) // kapasitas 2

	if r := postLogout(t, app, "Bearer x"); r.status != 200 {
		t.Fatalf("req1: %d", r.status)
	}
	if r := postLogout(t, app, "Bearer x"); r.status != 200 {
		t.Fatalf("req2: %d", r.status)
	}
	r := postLogout(t, app, "Bearer x")
	if r.status != fiber.StatusTooManyRequests {
		t.Fatalf("req3: status %d, mau 429", r.status)
	}
}
