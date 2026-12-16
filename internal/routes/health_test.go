package routes_test

import (
	"app-kita/internal/cache"
	"app-kita/internal/config"
	"app-kita/internal/handler"
	"app-kita/internal/mailer"
	"app-kita/internal/ratelimit"
	"app-kita/internal/routes"
	"app-kita/internal/testdb"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func setupHealthApp(t *testing.T, redisPing handler.PingFunc) (*fiber.App, *handler.HealthHandler) {
	t.Helper()
	db := testdb.Open(t)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	telemetry := &handler.HTTPTelemetry{}
	app := fiber.New()
	app.Use(telemetry.Middleware())

	hh := handler.NewHealthHandler(db, redisPing, cache.NoopStore{}, telemetry)
	routes.SetupRoutesWithOptions(
		app, db, nopNotifier{}, &mailer.Recorder{},
		config.JWTConfig{Key: key, Issuer: "t", Audience: "t"},
		ratelimit.NewMemory(),
		routes.Options{Cache: cache.NoopStore{}, Health: hh},
	)
	return app, hh
}

func TestReadyz_ReadyDegradedAndDraining(t *testing.T) {
	// 1. Postgres OK + Redis OK -> 200 status="ready"
	appOK, hhOK := setupHealthApp(t, func(context.Context) error { return nil })
	resp, err := appOK.Test(httptest.NewRequest("GET", "/readyz", nil))
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	var got struct {
		Status string `json:"status"`
		Checks map[string]struct {
			Status string `json:"status"`
		} `json:"checks"`
	}
	_ = json.Unmarshal(body, &got)
	if resp.StatusCode != 200 || got.Status != "ready" || got.Checks["postgres"].Status != "ok" || got.Checks["redis"].Status != "ok" {
		t.Fatalf("mau 200 ready (pg=ok, redis=ok), dapat %d body=%s", resp.StatusCode, string(body))
	}

	// 2. Draining aktif (graceful shutdown) -> /readyz langsung 503, sementara /healthz tetap 200.
	hhOK.SetDraining(true)
	respDrain, _ := appOK.Test(httptest.NewRequest("GET", "/readyz", nil))
	if respDrain.StatusCode != 503 {
		t.Fatalf("saat draining, /readyz harus 503, dapat %d", respDrain.StatusCode)
	}
	respLive, _ := appOK.Test(httptest.NewRequest("GET", "/healthz", nil))
	if respLive.StatusCode != 200 {
		t.Fatalf("saat draining, /healthz (liveness) tetap 200, dapat %d", respLive.StatusCode)
	}

	// 3. Postgres OK tetapi Redis down -> 200 status="degraded" (selaras fail-open).
	appDeg, _ := setupHealthApp(t, func(context.Context) error { return errors.New("connection refused") })
	respDeg, _ := appDeg.Test(httptest.NewRequest("GET", "/readyz", nil))
	bodyDeg, _ := io.ReadAll(respDeg.Body)
	var gotDeg struct {
		Status string `json:"status"`
		Checks map[string]struct {
			Status string `json:"status"`
		} `json:"checks"`
	}
	_ = json.Unmarshal(bodyDeg, &gotDeg)
	if respDeg.StatusCode != 200 || gotDeg.Status != "degraded" || gotDeg.Checks["redis"].Status != "degraded" {
		t.Fatalf("saat Redis down & Postgres OK mau 200 degraded, dapat %d body=%s", respDeg.StatusCode, string(bodyDeg))
	}
}

func TestAdminRuntime_RequiresAdminKeyAndReportsTelemetry(t *testing.T) {
	t.Setenv("ADMIN_API_KEY", "kunci-runtime-test")
	app, _ := setupHealthApp(t, func(context.Context) error { return nil })

	// Tanpa X-Admin-Key -> 403
	if status, code := call(t, app, "GET", "/api/v1/admin/runtime", nil); status != 403 || code != "admin_forbidden" {
		t.Fatalf("tanpa kunci: mau 403 admin_forbidden, dapat %d %s", status, code)
	}

	// Dengan X-Admin-Key -> 200 + muat data cache, database_pool, http, go_runtime
	req := httptest.NewRequest("GET", "/api/v1/admin/runtime", nil)
	req.Header.Set("X-Admin-Key", "kunci-runtime-test")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET /api/v1/admin/runtime: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("mau 200, dapat %d body=%s", resp.StatusCode, string(body))
	}
	var parsed struct {
		Status string         `json:"status"`
		Data   map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("unmarshal runtime: %v", err)
	}
	for _, field := range []string{"uptime_seconds", "cache", "database_pool", "http", "go_runtime"} {
		if _, ok := parsed.Data[field]; !ok {
			t.Fatalf("field %q harus ada di /admin/runtime: %s", field, string(body))
		}
	}

	// Endpoint Prometheus juga dijaga X-Admin-Key dan membalas format exposition 0.0.4.
	if status, code := call(t, app, "GET", "/api/v1/admin/prometheus", nil); status != 403 || code != "admin_forbidden" {
		t.Fatalf("prometheus tanpa kunci: mau 403 admin_forbidden, dapat %d %s", status, code)
	}
	preq := httptest.NewRequest("GET", "/api/v1/admin/prometheus", nil)
	preq.Header.Set("X-Admin-Key", "kunci-runtime-test")
	presp, err := app.Test(preq)
	if err != nil {
		t.Fatalf("GET /api/v1/admin/prometheus: %v", err)
	}
	pbody, _ := io.ReadAll(presp.Body)
	if presp.StatusCode != 200 {
		t.Fatalf("prometheus mau 200, dapat %d", presp.StatusCode)
	}
	if ct := presp.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("prometheus content-type harus text/plain, dapat %q", ct)
	}
	text := string(pbody)
	for _, metric := range []string{
		"appkita_http_requests_total",
		"appkita_http_route_requests_total",
		"appkita_cache_hits_total",
		"appkita_db_pool_max_open",
		"appkita_go_goroutines",
	} {
		if !strings.Contains(text, "# TYPE "+metric) {
			t.Fatalf("metrik Prometheus %q tidak ditemukan:\n%s", metric, text)
		}
	}
	if !strings.Contains(text, `route="/api/v1/admin/runtime",status_class="2xx"`) {
		t.Fatalf("label route low-cardinality untuk /admin/runtime tidak ditemukan:\n%s", text)
	}
}
