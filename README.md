# App Kita — Backend

REST API untuk App Kita. Go + Fiber v3 + GORM + PostgreSQL.

Repo ini terpisah dari frontend Android (`../app_kita`) supaya bisa dikerjakan
independen (branch, CI, dan deploy sendiri).

> **Dokumentasi Arsitektur & Operasional:**
> - [Arsitektur Sistem & ADR](docs/ARCHITECTURE_AND_ADR.md) — diagram end-to-end (Offline-First Sync, Transactional Outbox, Redis Cache/Lock/PubSub, PLG Monitoring, Docker & CI/CD).
> - [Panduan Operasional & Runbook](docs/RUNBOOK.md) — cheat sheet dev harian, debug/tracing `request_id`, hemat baterai, simulasi Docker, CI/CD, dan checklist deploy cloud.

## Struktur

```
cmd/api/            entrypoint (main.go)
cmd/jwtkey/         pembuat private key JWT
internal/
  config/           env, koneksi DB + AutoMigrate, init Firebase, key JWT
  model/            entitas GORM + DTO request
  repository/       akses database (interface + impl)
  service/          business logic
  handler/          HTTP request/response
  authn/            kontrak identitas + JWT (Signer, Verifier, JWKS)
  middleware/       auth (Bearer token) + rate limit
  notifier/         FCM di balik interface Notifier
  scheduler/        sweeper (deteksi dosis overdue) + worker outbox FCM, goroutine di proses API
  routes/           registrasi endpoint + dependency injection
docs/               dokumentasi teknis (auth.md, code-guide.md)
postman/            koleksi Postman untuk uji manual
docker-compose.yml  PostgreSQL + pgAdmin untuk dev lokal
```

Alur dependensi satu arah: `routes → handler → service → repository → model`.

## Menjalankan

```bash
cp .env.example .env    # sesuaikan kredensial
make jwt-key            # sekali saja: private key penanda tangan JWT → jwt_private.pem
make db-up              # postgres :5432, pgadmin :5050
make run                # API di :8080 (ganti lewat env PORT)
```

Push notification butuh `serviceAccountKey.json` (Firebase Console → Project settings →
Service accounts) di root repo, atau set `FIREBASE_CREDENTIALS` ke path absolut. Tanpa
file itu server berhenti saat start.

## Autentikasi

Pola hybrid: **access token JWT** (EdDSA, 15 menit, diverifikasi tanpa DB) + **refresh token
opaque** (30 hari, berotasi, sekali pakai, disimpan hash-nya di DB), terikat ke `device_id`.
Service lain bisa memverifikasi access token lewat `/.well-known/jwks.json`. Konsep, alur kode,
kontrak API, dan panduan klien ada di [docs/auth.md](docs/auth.md).

```bash
# login → simpan access_token & refresh_token
POST /api/v1/auth/login   { "email": "...", "password": "..." }

# request terproteksi
GET  /api/v1/me           Authorization: Bearer <access_token>

# access token habis (401 code=token_expired) → tukar refresh token
POST /api/v1/auth/refresh { "refresh_token": "..." }

# semua request /api/v1 di atas wajib membawa header:
X-Device-ID: <uuid instalasi aplikasi>
```

Tanpa private key JWT server berhenti saat start. Buat dengan `make jwt-key`, atau set
`JWT_PRIVATE_KEY` (isi PEM) / `JWT_PRIVATE_KEY_FILE`. File `*.pem` tidak pernah di-commit, dan
semua instance API harus memakai key yang sama.

## Endpoint

| Method | Path                    | Auth   | Keterangan       |
|--------|-------------------------|--------|------------------|
| GET    | `/health`               |        | health check     |
| GET    | `/.well-known/jwks.json` |       | public key untuk verifikasi access token |
| POST   | `/api/v1/auth/register` |        | daftar + langsung login |
| POST   | `/api/v1/auth/login`    |        | login, dapat access + refresh token |
| POST   | `/api/v1/auth/refresh`  |        | tukar refresh token dengan pasangan baru |
| POST   | `/api/v1/auth/logout`   | Bearer | cabut sesi ini |
| POST   | `/api/v1/auth/logout-all` | Bearer + sesi | cabut semua sesi user |
| GET    | `/api/v1/me`            | Bearer | profil user |
| POST   | `/api/v1/devices`       | Bearer + sesi | daftar / refresh token FCM device milik sesi |
| POST   | `/api/v1/devices/:id/notifications` | Bearer + sesi | kirim notifikasi uji ke device sendiri |
| POST   | `/api/v1/links/invite` | Bearer + sesi | Patient: buat kode undangan (15 menit, sekali pakai) |
| POST   | `/api/v1/links/claim` | Bearer + sesi | Observer: tukar kode → status `claimed` (menunggu approve) |
| POST   | `/api/v1/links/approve` | Bearer + sesi | Patient: `claimed` → `active` (tanpa auto-approve) |
| POST   | `/api/v1/links/reject` | Bearer + sesi | Patient: tolak relasi `claimed` |
| POST   | `/api/v1/links/revoke` | Bearer + sesi | Patient: cabut relasi `active` (berlaku seketika) |
| GET    | `/api/v1/links/observers` | Bearer + sesi | "Siapa yang memantau saya" |
| POST   | `/api/v1/links/upgrade` | Bearer + sesi | Patient: naikkan relasi `active` → Penanggung Jawab (`MANAGE_LIMITED`) |
| GET    | `/api/v1/observed/:patient_id/today` | Bearer | Observer: status harian patient (ReBAC dicek tiap request) |
| POST   | `/api/v1/canary` | Bearer | ingest laporan alarm kenari (keandalan per merek) |
| GET    | `/api/v1/admin/reliability` | X-Admin-Key | agregat keandalan kenari per merek HP (±2 menit) |
| POST   | `/api/v1/manage-pin` | Bearer + sesi | Patient: aktifkan/ganti PIN step-up Penanggung Jawab |
| POST   | `/api/v1/proposals` | Bearer + sesi | Penanggung Jawab: ajukan perubahan jadwal/dosis/stok + PIN |
| GET    | `/api/v1/proposals/pending` | Bearer + sesi | Patient: daftar usulan menunggu konfirmasi |
| PATCH  | `/api/v1/proposals/:id` | Bearer + sesi | Patient: `applied`/`rejected` (expired 48 jam, tak pernah auto-apply) |
| POST   | `/api/send-notification` | Bearer + sesi | kirim ke token FCM mentah (uji coba, hapus sebelum production) |

"Bearer + sesi" = selain JWT sah, sesinya dicek ke DB supaya logout berlaku seketika di route
itu. Route "Bearer" saja hanya memverifikasi tanda tangan JWT (access token tetap sah ≤ 15 menit
setelah logout).

Registrasi device idempoten dan selalu memperbarui device milik sesi yang sedang login (id
device diambil dari sesi), jadi kirim ulang tiap app dibuka dan tiap `onNewToken` aman:

```json
POST /api/v1/devices
Authorization: Bearer <access_token>
{ "fcm_token": "<token>", "app_version": "1.0", "notif_enabled": true, "exact_alarm_allowed": true }
```

Kirim notifikasi: `410` berarti token mati (sudah dihapus dari DB, device perlu daftar
ulang), `422` device belum punya token, `404` device tidak ada atau milik user lain, `502` FCM gagal.

## Menambah modul baru

1. `internal/model/<nama>.go` — struct + DTO
2. `internal/repository/<nama>_repository.go` — interface + impl, `ctx` di setiap method
3. `internal/service/<nama>_service.go` — validasi + logic, error input dibungkus `ErrValidation`
4. `internal/handler/<nama>_handler.go` — parsing + response
5. Daftarkan di `internal/routes/routes.go` dan `AutoMigrate` di `internal/config/db.go`
6. Test di `internal/service/<nama>_service_test.go` dengan repo palsu (tanpa DB)

Kalau route butuh login, pasang `requireAuth` di depan handler, dan tambah
`requireActiveSession` untuk aksi yang mengubah data penting (lihat [docs/auth.md](docs/auth.md) §1.9).
Ambil user dari `middleware.CurrentUser(c)` dan device dari `middleware.DeviceID(c)`, jangan
pernah dari body request.

## Konvensi

- **Import:** grup pertama paket modul + standard library, grup kedua pihak ketiga.
- **Metadata klien lewat header, bukan body.** `X-Device-ID` wajib di semua `/api/v1`, divalidasi
  sekali oleh `middleware.RequireDeviceID`. Body hanya berisi data milik request itu.
- **Respons sukses:** `{"status": "success", "message": "...", "data": ...}`.
- **Respons error:** `{"status": "error", "message": "..."}`. Tambahkan `"code"` kalau klien
  perlu bereaksi otomatis terhadap error itu (contoh: auth, `token_expired` → refresh).
- **Sebelum commit:** `make test`, `make vet`, `make lint`.

## Rate limit

Endpoint auth dibatasi untuk meredam brute force / credential stuffing memakai **token bucket**
gaya burst: tiap kunci punya "ember" berkapasitas tertentu (burst) yang diisi ulang dengan laju
tetap. Beberapa request beruntun diizinkan (menyerap double-tap / retry wajar), lalu terkunci ke
laju rata-rata; request yang melewati batas dibalas `429` dengan `code=rate_limited` dan header
`Retry-After`.

Nilai batas per endpoint bisa berubah dan **tidak dicantumkan di sini**; sumber kebenarannya ada
di `internal/routes/routes.go`, didefinisikan lewat variabel rule bernama:

| Endpoint                  | Variabel rule   | Kunci    |
|---------------------------|-----------------|----------|
| `POST /auth/register`     | `registerRule`  | per IP   |
| `POST /auth/login`        | `loginIPRule`   | per IP   |
| `POST /auth/login` (gagal)| `loginFailRule` | per email|
| `POST /auth/refresh`      | `refreshRule`   | per IP   |
| `POST /auth/logout`       | `logoutRule`    | per user |
| `POST /auth/logout-all`   | `logoutAllRule` | per user |

Tiap rule dibentuk dengan `ratelimit.RuleFromWindow(max, window)` → kapasitas `max`, refill
`max/window`. Dua dimensi (IP + email) saling menutup: per-IP meredam satu mesin yang membanjiri,
per-email meredam tebak password satu akun yang disebar ke banyak IP. Login **sukses** tidak
mengurangi jatah per-email.

> Catatan: `loginFailRule` adalah pagar brute-force per email. Untuk pagar atas jumlah total
> jangka panjang bisa ditumpuk limiter kedua berbasis window — belum dipasang saat ini.

**Penyimpanan penghitung.** Default di memori proses: cukup untuk **satu** instance, tapi hilang
saat restart dan tidak dibagi antar-instance (batas efektif terkali jumlah instance). Untuk deploy
multi-instance, arahkan ke Redis lewat env:

```
REDIS_HOST=localhost   # kosong = pakai memori
REDIS_PORT=6379
REDIS_USERNAME=
REDIS_PASSWORD=
REDIS_DB=0
```

`make db-up` sudah menyalakan Redis di `:6379`. Semua instance API harus menunjuk Redis yang sama.

**Di balik reverse proxy** (Nginx / Cloudflare / load balancer), `c.IP()` bisa jadi IP proxy
sehingga limit per-IP berlaku ke semua user sekaligus. Set `fiber.Config.TrustProxy` +
`ProxyHeader` saat deploy supaya IP klien asli yang terbaca.
