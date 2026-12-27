package handler

import (
	"app-kita/internal/buildinfo"
	"app-kita/internal/cache"
	"context"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// PingFunc adalah fungsi pengecekan koneksi ringan (mis. Redis Ping).
type PingFunc func(ctx context.Context) error

type routeMetricKey struct {
	method      string
	route       string
	statusClass string
}

type routeCounters struct {
	count      atomic.Int64
	durationNs atomic.Int64
}

type routeSnapshot struct {
	method       string
	route        string
	statusClass  string
	count        int64
	durationSecs float64
}

// HTTPTelemetry menghitung jumlah request, in-flight, error 5xx, total durasi, dan breakdown
// per route template (low-cardinality: memakai pola route Fiber seperti /observed/:patient_id/history,
// BUKAN URL mentah berisi UUID/request_id agar Prometheus tidak meledak kardinalitasnya).
type HTTPTelemetry struct {
	total      atomic.Int64
	inFlight   atomic.Int64
	errors5x   atomic.Int64
	durationNs atomic.Int64

	routesMu sync.RWMutex
	routes   map[routeMetricKey]*routeCounters
}

func (t *HTTPTelemetry) Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		t.total.Add(1)
		t.inFlight.Add(1)
		defer t.inFlight.Add(-1)

		err := c.Next()
		durNs := time.Since(start).Nanoseconds()
		t.durationNs.Add(durNs)

		status := c.Response().StatusCode()
		if err != nil {
			if fe, ok := err.(*fiber.Error); ok {
				status = fe.Code
			} else if status < 400 {
				status = fiber.StatusInternalServerError
			}
		}
		if status >= 500 {
			t.errors5x.Add(1)
		}

		routePath := ""
		if r := c.Route(); r != nil {
			routePath = r.Path
		}
		if routePath == "" {
			routePath = "unmatched"
		}
		t.recordRoute(c.Method(), routePath, statusClassOf(status), durNs)
		return err
	}
}

func statusClassOf(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	case status >= 200:
		return "2xx"
	default:
		return "1xx"
	}
}

func (t *HTTPTelemetry) recordRoute(method, route, statusClass string, durNs int64) {
	k := routeMetricKey{method: method, route: route, statusClass: statusClass}
	t.routesMu.RLock()
	rc := t.routes[k]
	t.routesMu.RUnlock()
	if rc == nil {
		t.routesMu.Lock()
		if t.routes == nil {
			t.routes = make(map[routeMetricKey]*routeCounters)
		}
		rc = t.routes[k]
		if rc == nil {
			rc = &routeCounters{}
			t.routes[k] = rc
		}
		t.routesMu.Unlock()
	}
	rc.count.Add(1)
	rc.durationNs.Add(durNs)
}

func (t *HTTPTelemetry) routeSnapshots() []routeSnapshot {
	if t == nil {
		return nil
	}
	t.routesMu.RLock()
	out := make([]routeSnapshot, 0, len(t.routes))
	for k, rc := range t.routes {
		out = append(out, routeSnapshot{
			method:       k.method,
			route:        k.route,
			statusClass:  k.statusClass,
			count:        rc.count.Load(),
			durationSecs: float64(rc.durationNs.Load()) / 1e9,
		})
	}
	t.routesMu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].route != out[j].route {
			return out[i].route < out[j].route
		}
		if out[i].method != out[j].method {
			return out[i].method < out[j].method
		}
		return out[i].statusClass < out[j].statusClass
	})
	return out
}

type HTTPTelemetrySnapshot struct {
	TotalRequests     int64   `json:"total_requests"`
	InFlightRequests  int64   `json:"in_flight_requests"`
	ServerErrors5xx   int64   `json:"server_errors_5xx"`
	TotalDurationSecs float64 `json:"total_duration_seconds"`
}

func (t *HTTPTelemetry) Snapshot() HTTPTelemetrySnapshot {
	if t == nil {
		return HTTPTelemetrySnapshot{}
	}
	return HTTPTelemetrySnapshot{
		TotalRequests:     t.total.Load(),
		InFlightRequests:  t.inFlight.Load(),
		ServerErrors5xx:   t.errors5x.Load(),
		TotalDurationSecs: math.Round(float64(t.durationNs.Load())/1e9*10000) / 10000,
	}
}

// HealthHandler mengelola liveness (/healthz), readiness (/readyz), serta state draining saat
// server menerima SIGTERM/SIGINT.
type HealthHandler struct {
	db          *gorm.DB
	redisPing   PingFunc
	cacheStore  cache.Store
	telemetry   *HTTPTelemetry
	startedAt   time.Time
	draining    atomic.Bool
	redisActive bool
}

func NewHealthHandler(db *gorm.DB, redisPing PingFunc, cacheStore cache.Store, telemetry *HTTPTelemetry) *HealthHandler {
	if cacheStore == nil {
		cacheStore = cache.NoopStore{}
	}
	return &HealthHandler{
		db:          db,
		redisPing:   redisPing,
		cacheStore:  cacheStore,
		telemetry:   telemetry,
		startedAt:   time.Now().UTC(),
		redisActive: redisPing != nil,
	}
}

// SetDraining menandai server sedang menuju shutdown sehingga /readyz langsung membalas 503
// dan load balancer berhenti mengirim trafik baru.
func (h *HealthHandler) SetDraining(v bool) {
	h.draining.Store(v)
}

// Live menangani GET /health dan GET /healthz (Liveness Probe): cepat, tanpa menyentuh DB/Redis,
// cukup membuktikan proses Go dan event loop HTTP hidup.
func (h *HealthHandler) Live(c fiber.Ctx) error {
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status":  "ok",
		"message": "App-Kita Backend is running",
	})
}

type depCheck struct {
	Status    string `json:"status"`
	LatencyMs int64  `json:"latency_ms,omitempty"`
}

// Ready menangani GET /readyz (Readiness Probe):
//   - 503 jika server sedang draining (graceful shutdown) atau Postgres gagal di-ping.
//   - 200 status="degraded" jika Postgres sehat tetapi Redis terputus (selaras prinsip fail-open).
//   - 200 status="ready" jika seluruh dependency sehat.
func (h *HealthHandler) Ready(c fiber.Ctx) error {
	if h.draining.Load() {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"status": "draining",
		})
	}

	ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
	defer cancel()

	checks := map[string]depCheck{}
	pgOK := false
	pgStart := time.Now()
	if h.db != nil {
		if sqlDB, err := h.db.DB(); err == nil && sqlDB.PingContext(ctx) == nil {
			pgOK = true
		}
	}
	if pgOK {
		checks["postgres"] = depCheck{Status: "ok", LatencyMs: time.Since(pgStart).Milliseconds()}
	} else {
		checks["postgres"] = depCheck{Status: "down", LatencyMs: time.Since(pgStart).Milliseconds()}
	}

	redisDegraded := false
	if h.redisPing == nil {
		checks["redis"] = depCheck{Status: "disabled"}
	} else {
		rStart := time.Now()
		if err := h.redisPing(ctx); err != nil {
			redisDegraded = true
			checks["redis"] = depCheck{Status: "degraded", LatencyMs: time.Since(rStart).Milliseconds()}
		} else {
			checks["redis"] = depCheck{Status: "ok", LatencyMs: time.Since(rStart).Milliseconds()}
		}
	}

	if !pgOK {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"status": "not_ready",
			"checks": checks,
		})
	}
	overall := "ready"
	if redisDegraded {
		overall = "degraded"
	}
	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": overall,
		"checks": checks,
	})
}

// Runtime menangani GET /api/v1/admin/runtime (dijaga X-Admin-Key): ringkasan telemetri cache
// hit-rate Redis, pool Postgres, goroutine/memori Go, dan counter request HTTP.
func (h *HealthHandler) Runtime(c fiber.Ctx) error {
	cs := h.cacheStore.Stats()
	totalLookups := cs.Hits + cs.Misses
	hitRate := 0.0
	if totalLookups > 0 {
		hitRate = math.Round(float64(cs.Hits)/float64(totalLookups)*10000) / 100
	}

	var dbPool fiber.Map
	if h.db != nil {
		if sqlDB, err := h.db.DB(); err == nil {
			st := sqlDB.Stats()
			dbPool = fiber.Map{
				"max_open_connections": st.MaxOpenConnections,
				"open_connections":     st.OpenConnections,
				"in_use":               st.InUse,
				"idle":                 st.Idle,
				"wait_count":           st.WaitCount,
				"wait_duration_ms":     st.WaitDuration.Milliseconds(),
			}
		}
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "success",
		"data": fiber.Map{
			"build":          buildinfo.Current(),
			"uptime_seconds": int64(time.Since(h.startedAt).Seconds()),
			"draining":       h.draining.Load(),
			"cache": fiber.Map{
				"redis_enabled":    h.redisActive,
				"hits":             cs.Hits,
				"misses":           cs.Misses,
				"hit_rate_percent": hitRate,
				"invalidations":    cs.Invalidations,
				"errors":           cs.Errors,
			},
			"database_pool": dbPool,
			"http":          h.telemetry.Snapshot(),
			"go_runtime": fiber.Map{
				"goroutines": runtime.NumGoroutine(),
				"alloc_mb":   math.Round(float64(mem.Alloc)/(1024*1024)*100) / 100,
				"sys_mb":     math.Round(float64(mem.Sys)/(1024*1024)*100) / 100,
				"num_gc":     mem.NumGC,
			},
		},
	})
}

// Prometheus menangani GET /api/v1/admin/prometheus (dijaga X-Admin-Key) dan mengeluarkan seluruh
// metrik runtime/cache/DB/HTTP dalam Prometheus Text Exposition Format 0.0.4 tanpa dependency berat.
func (h *HealthHandler) Prometheus(c fiber.Ctx) error {
	cs := h.cacheStore.Stats()
	hs := h.telemetry.Snapshot()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	boolNum := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}

	var b strings.Builder
	writeMetric := func(name, mtype, help, value string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %s\n", name, help, name, mtype, name, value)
	}

	// Build provenance & server lifecycle
	bi := buildinfo.Current()
	fmt.Fprintln(&b, "# HELP appkita_build_info Build version, commit SHA, and build timestamp.")
	fmt.Fprintln(&b, "# TYPE appkita_build_info gauge")
	fmt.Fprintf(&b, "appkita_build_info{version=%q,commit=%q,built_at=%q} 1\n",
		bi.Version, bi.ShortCommit, bi.BuiltAt)

	writeMetric("appkita_uptime_seconds", "gauge", "Server uptime in seconds.",
		fmt.Sprintf("%d", int64(time.Since(h.startedAt).Seconds())))
	writeMetric("appkita_draining", "gauge", "1 if server is shutting down (draining), else 0.",
		fmt.Sprintf("%d", boolNum(h.draining.Load())))

	// HTTP traffic
	writeMetric("appkita_http_requests_total", "counter", "Total HTTP requests handled.",
		fmt.Sprintf("%d", hs.TotalRequests))
	writeMetric("appkita_http_in_flight_requests", "gauge", "Current in-flight HTTP requests.",
		fmt.Sprintf("%d", hs.InFlightRequests))
	writeMetric("appkita_http_errors_5xx_total", "counter", "Total HTTP 5xx server errors.",
		fmt.Sprintf("%d", hs.ServerErrors5xx))
	writeMetric("appkita_http_request_duration_seconds_sum", "counter", "Cumulative HTTP request duration in seconds.",
		fmt.Sprintf("%.6f", hs.TotalDurationSecs))

	// HTTP breakdown per route template (low-cardinality, aman untuk Prometheus)
	if routes := h.telemetry.routeSnapshots(); len(routes) > 0 {
		fmt.Fprintln(&b, "# HELP appkita_http_route_requests_total Total HTTP requests per route template and status class.")
		fmt.Fprintln(&b, "# TYPE appkita_http_route_requests_total counter")
		for _, r := range routes {
			fmt.Fprintf(&b, "appkita_http_route_requests_total{method=%q,route=%q,status_class=%q} %d\n",
				r.method, r.route, r.statusClass, r.count)
		}
		fmt.Fprintln(&b, "# HELP appkita_http_route_duration_seconds_sum Cumulative HTTP duration per route template and status class.")
		fmt.Fprintln(&b, "# TYPE appkita_http_route_duration_seconds_sum counter")
		for _, r := range routes {
			fmt.Fprintf(&b, "appkita_http_route_duration_seconds_sum{method=%q,route=%q,status_class=%q} %.6f\n",
				r.method, r.route, r.statusClass, r.durationSecs)
		}
	}

	// Redis cache
	writeMetric("appkita_cache_redis_enabled", "gauge", "1 if Redis cache backend is enabled, else 0.",
		fmt.Sprintf("%d", boolNum(h.redisActive)))
	writeMetric("appkita_cache_hits_total", "counter", "Total Redis cache hits.",
		fmt.Sprintf("%d", cs.Hits))
	writeMetric("appkita_cache_misses_total", "counter", "Total Redis cache misses.",
		fmt.Sprintf("%d", cs.Misses))
	writeMetric("appkita_cache_invalidations_total", "counter", "Total Redis cache version/key invalidations.",
		fmt.Sprintf("%d", cs.Invalidations))
	writeMetric("appkita_cache_errors_total", "counter", "Total Redis cache fail-open errors.",
		fmt.Sprintf("%d", cs.Errors))

	// PostgreSQL connection pool
	if h.db != nil {
		if sqlDB, err := h.db.DB(); err == nil {
			st := sqlDB.Stats()
			writeMetric("appkita_db_pool_max_open", "gauge", "Maximum open Postgres connections configured.",
				fmt.Sprintf("%d", st.MaxOpenConnections))
			writeMetric("appkita_db_pool_open", "gauge", "Current open Postgres connections.",
				fmt.Sprintf("%d", st.OpenConnections))
			writeMetric("appkita_db_pool_in_use", "gauge", "Postgres connections currently in use.",
				fmt.Sprintf("%d", st.InUse))
			writeMetric("appkita_db_pool_idle", "gauge", "Idle Postgres connections in pool.",
				fmt.Sprintf("%d", st.Idle))
			writeMetric("appkita_db_pool_wait_total", "counter", "Total requests that waited for a Postgres connection.",
				fmt.Sprintf("%d", st.WaitCount))
			writeMetric("appkita_db_pool_wait_duration_seconds_total", "counter", "Total time blocked waiting for Postgres connections.",
				fmt.Sprintf("%.6f", st.WaitDuration.Seconds()))
		}
	}

	// Go runtime
	writeMetric("appkita_go_goroutines", "gauge", "Current number of Go goroutines.",
		fmt.Sprintf("%d", runtime.NumGoroutine()))
	writeMetric("appkita_go_mem_alloc_bytes", "gauge", "Bytes of allocated heap objects.",
		fmt.Sprintf("%d", mem.Alloc))
	writeMetric("appkita_go_mem_sys_bytes", "gauge", "Total bytes of memory obtained from the OS.",
		fmt.Sprintf("%d", mem.Sys))
	writeMetric("appkita_go_gc_cycles_total", "counter", "Completed Go GC cycles.",
		fmt.Sprintf("%d", mem.NumGC))

	c.Set(fiber.HeaderContentType, "text/plain; version=0.0.4; charset=utf-8")
	return c.Status(fiber.StatusOK).SendString(b.String())
}
