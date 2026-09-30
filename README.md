# App Kita — Backend

REST API untuk App Kita. Go + Fiber v3 + GORM + PostgreSQL.

Repo ini terpisah dari frontend Android (`../app_kita`) supaya bisa dikerjakan
independen (branch, CI, dan deploy sendiri).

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
POST /api/v1/auth/login   { "email": "...", "password": "...", "device_id": "<uuid>" }

# request terproteksi
GET  /api/v1/me           Authorization: Bearer <access_token>

# access token habis (401 code=token_expired) → tukar refresh token
POST /api/v1/auth/refresh { "refresh_token": "...", "device_id": "<uuid>" }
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
| GET    | `/api/v1/templates`     |        | list             |
| GET    | `/api/v1/templates/:id` |        | detail           |
| POST   | `/api/v1/templates`     |        | create           |
| PUT    | `/api/v1/templates/:id` |        | update           |
| DELETE | `/api/v1/templates/:id` |        | delete (soft)    |
| POST   | `/api/v1/devices`       | Bearer + sesi | daftar / refresh token FCM device milik sesi |
| POST   | `/api/v1/devices/:id/notifications` | Bearer + sesi | kirim notifikasi uji ke device sendiri |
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

`templates` adalah modul contoh — copy polanya untuk entitas baru, lalu daftarkan
model di `internal/config/db.go` (AutoMigrate) dan route di `internal/routes/routes.go`.

## Menambah modul baru

1. `internal/model/<nama>.go` — struct + DTO
2. `internal/repository/<nama>_repository.go` — interface + impl, `ctx` di setiap method
3. `internal/service/<nama>_service.go` — validasi + logic, error input dibungkus `ErrValidation`
4. `internal/handler/<nama>_handler.go` — parsing + response
5. Daftarkan di `internal/routes/routes.go` dan `AutoMigrate` di `internal/config/db.go`
6. Test di `internal/service/<nama>_service_test.go` dengan repo palsu (tanpa DB)

Kalau route butuh login, pasang `requireAuth` di depan handler, dan tambah
`requireActiveSession` untuk aksi yang mengubah data penting (lihat [docs/auth.md](docs/auth.md) §1.9).
Ambil user dari `middleware.CurrentUser(c)`, jangan pernah dari body request.

## Konvensi

- **Import:** grup pertama paket modul + standard library, grup kedua pihak ketiga.
- **Respons sukses:** `{"status": "success", "message": "...", "data": ...}`.
- **Respons error:** `{"status": "error", "message": "..."}`. Tambahkan `"code"` kalau klien
  perlu bereaksi otomatis terhadap error itu (contoh: auth, `token_expired` → refresh).
- **Sebelum commit:** `make test`, `make vet`, `make lint`.
