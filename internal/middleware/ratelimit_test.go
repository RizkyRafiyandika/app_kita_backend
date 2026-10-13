package middleware

import (
	"app-kita/internal/authn"
	"app-kita/internal/ratelimit"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestLimitByIP_BlocksAfterCapacity(t *testing.T) {
	lim := ratelimit.NewMemory()

	app := fiber.New()
	// Kapasitas 2 dalam 1 menit: 2 request lolos, ke-3 kena 429.
	app.Get("/", LimitByIP(lim, "test", ratelimit.RuleFromWindow(2, time.Minute)), func(c fiber.Ctx) error {
		return c.SendString("ok")
	})

	do := func() int {
		req := httptest.NewRequest(fiber.MethodGet, "/", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if s := do(); s != 200 {
		t.Fatalf("request 1: status %d, mau 200", s)
	}
	if s := do(); s != 200 {
		t.Fatalf("request 2: status %d, mau 200", s)
	}
	// request ke-3 harus 429 dengan header Retry-After.
	req := httptest.NewRequest(fiber.MethodGet, "/", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != fiber.StatusTooManyRequests {
		t.Fatalf("request 3: status %d, mau 429", resp.StatusCode)
	}
	if resp.Header.Get(fiber.HeaderRetryAfter) == "" {
		t.Error("request 3: header Retry-After kosong")
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "rate_limited") {
		t.Errorf("body = %s, mau mengandung code rate_limited", body)
	}
}

func TestLimitFailedLoginByEmail_SuccessIsRefunded(t *testing.T) {
	lim := ratelimit.NewMemory()

	app := fiber.New()
	// Kapasitas 2 percobaan gagal per email. Handler membalas sesuai query ?fail=1.
	app.Post("/login",
		LimitFailedLoginByEmail(lim, "login", ratelimit.RuleFromWindow(2, 15*time.Minute)),
		func(c fiber.Ctx) error {
			if c.Query("fail") == "1" {
				return c.Status(fiber.StatusUnauthorized).SendString("bad creds")
			}
			return c.SendString("ok")
		},
	)

	post := func(fail bool) int {
		url := "/login"
		if fail {
			url += "?fail=1"
		}
		req := httptest.NewRequest(fiber.MethodPost, url, strings.NewReader(`{"email":"budi@example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// Banyak login SUKSES tidak boleh kehabisan jatah karena token dikembalikan.
	for i := 0; i < 5; i++ {
		if s := post(false); s != 200 {
			t.Fatalf("login sukses ke-%d: status %d, mau 200", i+1, s)
		}
	}

	// Dua kegagalan: masih dilayani (dihitung, tapi belum lewat batas).
	if s := post(true); s != 401 {
		t.Fatalf("gagal 1: status %d, mau 401", s)
	}
	if s := post(true); s != 401 {
		t.Fatalf("gagal 2: status %d, mau 401", s)
	}
	// Kegagalan ke-3 melewati kapasitas -> 429.
	if s := post(true); s != fiber.StatusTooManyRequests {
		t.Fatalf("gagal 3: status %d, mau 429", s)
	}
}


// setUser memasang Principal ke konteks seperti yang dilakukan RequireAuth, supaya
// LimitByUser bisa diuji terisolasi tanpa JWT asli.
func setUser(userID string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if userID != "" {
			fiber.Locals(c, principalKey{}, authn.Principal{UserID: userID})
		}
		return c.Next()
	}
}

func ok(c fiber.Ctx) error { return c.SendString("ok") }

func TestLimitByUser_PerUserIsolationAndCap(t *testing.T) {
	lim := ratelimit.NewMemory()

	app := fiber.New()
	// Kapasitas 2 per user per menit.
	app.Get("/u1", setUser("u1"), LimitByUser(lim, "notif", ratelimit.RuleFromWindow(2, time.Minute)), ok)
	app.Get("/u2", setUser("u2"), LimitByUser(lim, "notif", ratelimit.RuleFromWindow(2, time.Minute)), ok)

	hit := func(path string) int {
		req := httptest.NewRequest(fiber.MethodGet, path, nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// u1 habiskan jatahnya: 2 lolos, ke-3 kena 429.
	if s := hit("/u1"); s != 200 {
		t.Fatalf("u1 req1: %d", s)
	}
	if s := hit("/u1"); s != 200 {
		t.Fatalf("u1 req2: %d", s)
	}
	if s := hit("/u1"); s != fiber.StatusTooManyRequests {
		t.Fatalf("u1 req3: %d, mau 429", s)
	}

	// u2 TIDAK terpengaruh jatah u1 (bukti kunci per-user, bukan global).
	if s := hit("/u2"); s != 200 {
		t.Fatalf("u2 req1: %d, mau 200 (harus independen dari u1)", s)
	}
}

func TestLimitByUser_FailsOpenWhenNoUser(t *testing.T) {
	lim := ratelimit.NewMemory()

	app := fiber.New()
	// Tanpa setUser: user id kosong (RequireAuth tidak dipasang). Harus fail-open: tetap lolos.
	app.Get("/", LimitByUser(lim, "notif", ratelimit.RuleFromWindow(1, time.Minute)), ok)

	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(fiber.MethodGet, "/", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("req %d: status %d, mau 200 (fail-open saat user id kosong)", i+1, resp.StatusCode)
		}
	}
}
