# Arsitektur Sistem & Architectural Decision Records (ADR) — App Kita

Dokumen ini merangkum arsitektur end-to-end **App Kita** (aplikasi pengingat obat keluarga berbasis **Offline-First Android + Modular Monolith Go Backend**) beserta alasan teknis (*why* & *trade-offs*) di balik setiap keputusan besar.

---

## 1. Diagram Arsitektur Keseluruhan

```mermaid
flowchart TB
    subgraph Android["Android Client (Offline-First - Kotlin, Compose, Room)"]
        UI["Jetpack Compose UI (Material 3)"]
        Room["Room SQLite (Source of Truth Jadwal & Statistik)"]
        Alarm["AlarmManager + Local Notifications"]
        SyncW["WorkManager Chunked Sync (client_rev Guard)"]
        UI --> Room
        Room --> Alarm
        Room --> SyncW
    end

    subgraph Edge["Ingress / Reverse Proxy"]
        Proxy["TLS Reverse Proxy (Cloud / ngrok dev)"]
    end

    subgraph Backend["Go Modular Monolith API (Fiber v3)"]
        MW["Middleware: RequestID -> Recover -> AccessLog -> HTTPTelemetry -> RateLimit -> Auth/SessionCache"]
        API["REST Handlers & Domain Services (Auth, Sync, Family, Manage)"]
        OutboxW["OutboxWorker (FCM Push + Backoff Retry)"]
        Sweep["Sweeper & Janitor (Distributed Lock)"]
        Health["/healthz, /readyz, /admin/runtime, /admin/prometheus"]
        MW --> API
    end

    subgraph Data["Data & Coordination Layer"]
        PG[("PostgreSQL 16 (Primary DB + notification_outbox + goose migrations)")]
        Redis[("Redis 7 (Rate Limit, Cache-Aside, Session Cache, Lua Lock, Pub/Sub Wake)")]
        FCM["Firebase Cloud Messaging (FCM)"]
    end

    subgraph Obs["Observability - PLG Stack (Opsional via --profile monitoring)"]
        Prom["Prometheus (Metrics Scrape 5s)"]
        Promtail["Promtail (JSON Log Shipper)"]
        Loki["Grafana Loki (Structured Metadata: request_id)"]
        Grafana["Grafana Dashboard (:3000)"]
        Prom --> Grafana
        Promtail --> Loki --> Grafana
    end

    SyncW -- "HTTPS (Batch 100 items / 200 occ)" --> Proxy
    UI -- "GET /family/overview (1 request)" --> Proxy
    Proxy --> MW
    API --> PG
    API -. "Fail-Open Cache & O(1) Invalidation" .-> Redis
    Sweep -- "SET NX EX + Lua Unlock" --> Redis
    Sweep --> PG
    OutboxW --> PG
    OutboxW -- "Push" --> FCM
    FCM -. "Notifikasi Keluarga" .-> Android
    API -. "Pub/Sub Wake" .-> Redis -. "Wake" .-> OutboxW
    Prom -- "Bearer Scrape" --> Health
    Backend -. "JSON Logs (slog)" .-> Promtail
```

---

## 2. Architectural Decision Records (ADR)

### ADR-01 — Offline-First Client dengan Chunked Sync & Optimistic `client_rev` Guard
- **Konteks:** Pengguna (termasuk lansia) harus tetap mendapat alarm obat dan bisa menandai *Sudah diminum* meski HP tanpa sinyal berhari-hari.
- **Keputusan:**
  - Room SQLite di HP menjadi *source of truth* untuk jadwal, alarm (`AlarmManager`), dan statistik pribadi (`OccurrenceDao.observeDaySummaries`).
  - `SyncRepository` memecah antrean unsynced menjadi batch kecil (`MAX_ITEMS_PER_BATCH = 100`, `MAX_OCCURRENCES_PER_BATCH = 200`, urut jadwal terbaru) dan hanya mengirim `active_item_ids` di batch terakhir agar `pruneOrphans` server tidak menonaktifkan item terlalu dini.
  - Penandaan `syncedAt` memakai guard `WHERE id = :id AND clientRev = :clientRev` dalam satu `@Transaction` untuk mencegah *race condition* kehilangan update lokal saat HTTP sync sedang berjalan.
- **Alternatif yang ditolak:** Server-first (gagal saat offline) dan single-payload sync (kena batas `HTTP 400` permanen jika backlog offline besar).

### ADR-02 — Transactional Outbox Pattern di PostgreSQL (Bukan Pure Redis Queue)
- **Konteks:** Notifikasi FCM ke keluarga tidak boleh hilang ketika jaringan/FCM sedang gangguan, tapi juga tidak boleh dikirim terlambat keesokan harinya.
- **Keputusan:**
  - Notifikasi ditulis ke tabel `notification_outbox` di **transaksi Postgres yang sama** dengan perubahan domain (bebas *dual-write problem*) dilengkapi `dedupe_key` unik.
  - `OutboxWorker` mengirim secara asinkron dengan *exponential backoff* (`1m → 2m → 4m → ... → max 30m`), batas maksimal `12` percobaan (~4 jam), dan pemeriksaan `TTL` (`item.Expired`).
  - Redis Pub/Sub hanya dipakai sebagai sinyal ringan (`appkita:outbox:wake`) untuk membangunkan worker lintas instance secara instan.
- **Alternatif yang ditolak:** Langsung push ke Redis Queue/RabbitMQ dari handler (rawan kehilangan notif jika DB commit tapi broker gagal, serta menambah kompleksitas operasional sebelum throughput membutuhkannya).

### ADR-03 — Multi-Instance Redis Strategy (Fail-Open + O(1) Versioned Invalidation + Lua Unlock)
- **Konteks:** Backend harus bisa di-scale ke banyak instance tanpa *double-sweep*, *double rate-limit*, atau data cache yang basi/bocor secara keamanan.
- **Keputusan:**
  - **Satu shared pool (`config.ConnectRedis`)** dengan prinsip **fail-open**: saat `REDIS_HOST` kosong atau Redis gangguan, API otomatis fallback ke Postgres/memori tanpa membalas `500`.
  - **O(1) Versioned Namespace Invalidation (`INCR v:pat:<id>`, `INCR v:fam:<id>`, `INCR v:sess:<id>`):** Menghindari perintah `KEYS *` / `SCAN` yang memblokir Redis. Setiap `POST /sync`, perubahan izin keluarga, atau logout/revoke langsung membatalkan cache terkait seketika (*zero stale security window*).
  - **Distributed Lock (`SET NX EX` + Atomic Lua Compare-and-Delete Unlock):** Mencegah `Sweeper`/`Janitor` berjalan ganda lintas instance, dan menjamin instance yang telat selesai tidak pernah salah menghapus lock milik instance lain.
  - **Defense in Depth:** Redis lock mengoptimalkan efisiensi; Postgres `DedupeKey` dan transaksi DB tetap menjadi penjamin akhir kebenaran data.

### ADR-04 — Production Lifecycle: Graceful Shutdown, `/healthz` vs `/readyz`, & DB Pool
- **Konteks:** Deploy versi baru (*rolling update*) tidak boleh memutus request sync yang sedang berjalan atau meninggalkan lock Redis tergantung.
- **Keputusan:**
  - Menangkap `SIGINT`/`SIGTERM` lalu menjalankan urutan terstruktur: `SetDraining(true)` → HTTP `ShutdownWithTimeout(15s)` → batalkan context worker & tunggu `WaitGroup` selesai (melepas lock Redis) → tutup pool Redis & Postgres.
  - Memisahkan **Liveness (`/healthz`)** (cepat, tanpa DB/Redis, menghindari *cascading restart*) dengan **Readiness (`/readyz`)** (`503` saat *draining* atau Postgres down; `200 degraded` jika Postgres sehat tetapi Redis terputus — selaras dengan fail-open).
  - Membatasi `database/sql` pool eksplisit (`MaxOpenConns=25`, `MaxIdleConns=10`, `ConnMaxLifetime=30m`) + `DB_SSLMODE` dan timeout HTTP Fiber (`15s/30s/60s`).

### ADR-05 — Lightweight PLG Observability Stack (Prometheus + Loki + Grafana)
- **Konteks:** Perlu memantau kesehatan sistem, efektivitas cache Redis, endpoint error, sekaligus melacak `request_id` dalam 1 layar tanpa membebani RAM seperti ELK Stack.
- **Keputusan:**
  - **Prometheus (`GET /api/v1/admin/prometheus`, nol library berat):** Hanya menyimpan metrik ber-kardinalitas rendah (route template Fiber seperti `/api/v1/observed/:patient_id/history` + `status_class`), **tidak pernah** memasukkan `request_id` atau UUID user ke label Prometheus.
  - **Grafana Loki v3 + Promtail v3:** Menyimpan log JSON `slog` lengkap dengan `request_id`, `method`, `path`, `status` di **Structured Metadata** (cepat dicari, tanpa membebani indeks).
  - Dibungkus dalam Docker Compose `--profile monitoring` sehingga 0 MB RAM dipakai saat tidak dibutuhkan di dev harian.

### ADR-06 — Multi-Stage Containerization, Dedicated Migration Job, & Automated CI/CD
- **Konteks:** Aplikasi harus berjalan konsisten di laptop mana pun, aman dari kebocoran secret, dan terverifikasi otomatis di setiap perubahan kode.
- **Keputusan:**
  - Multi-stage `Dockerfile` (`golang:1.26-alpine` → `alpine:3.21`, image ~30 MB, user non-root `appkita`, `HEALTHCHECK /readyz`). Rahasia (`.env`, `jwt_private.pem`, `serviceAccountKey.json`) diblokir di `.dockerignore` dan hanya disuntikkan saat runtime.
  - Migrasi DB (`migrate up`) dijalankan sebagai step terpisah sebelum container `api` start (`service_completed_successfully`), mencegah balapan migrasi pada deploy multi-instance.
  - GitHub Actions CI menjalankan test integrasi Postgres + Redis asli untuk backend, unit test & APK build untuk Android, serta publikasi image otomatis ke `ghcr.io` pada branch `main` / tag `v*`.
