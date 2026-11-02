# Dokumentasi Backend App Kita

Titik masuk dokumentasi backend. Satu dokumen per fitur, dan setiap dokumen ditutup dengan bagian
**Kesesuaian dengan PRD v2**. Acuan produk: [PRD-v2.md](../../docs/PRD-v2.md).

---

## Daftar dokumen

| Dokumen | Isi | Bagian PRD | Lampiran A |
|---|---|---|---|
| [prd-v2-audit.md](prd-v2-audit.md) | **Hasil cek kesesuaian dengan PRD v2**: temuan, perbaikannya, dan yang masih terbuka | semua | 1–11 |
| [auth.md](auth.md) | Register, login, sesi hybrid (JWT + refresh token), satu perangkat aktif, hapus akun | §5.2, §12.4, §12.6, §13.3 | 4 |
| [sync.md](sync.md) | Data naik dari HP Patient: `shared_items`, `occurrences`, status turunan | §5.2, §6.1, §6.3, §12.4, §14.9 | 2, 5 |
| [notification.md](notification.md) | Device + token FCM, sweeper MISSED/UNREMINDED/NO_REPORT/CONTACT_LOST, `sync_request` + kabar susulan, outbox worker, template notifikasi di DB | §9.4, §12.5, §14.10 | 6, 7 |
| [family-link.md](family-link.md) | Undang, klaim, setujui, level izin, cabut; layar Observer | §9.4, §12.1–12.3, §12.6, §12.7, §14.7, §14.8 | 8, 9 |
| [manage.md](manage.md) | Penanggung Jawab: PIN step-up, proposal perubahan | §6.4, §12.3, §14.11 | 11 |
| [canary.md](canary.md) | Alarm kenari, `/admin/reliability`, `/admin/metrics`, request id + log | §8.6, §17 | 10 |
| [setup-checklist.md](setup-checklist.md) | **Yang masih perlu dikerjakan di luar kode**: DB dev, `.env`, Firebase Console, Android, uji di HP asli | – | 7 |
| [code-guide.md](code-guide.md) | Referensi per function mengikuti jalannya request. **Baru mencakup auth, device, dan notifikasi** | §13.2 | – |

---

## Konvensi umum

### Header

| Header | Wajib di | Isi |
|---|---|---|
| `X-Device-ID` | semua route `/api/v1/*` kecuali `/api/v1/admin/*` | UUID instalasi, dibuat klien sekali. Tanpa header ini → `400 validation_error` |
| `Authorization` | route terproteksi | `Bearer <access_token>` |
| `X-Request-ID` | opsional | id korelasi; dibuat server kalau kosong, selalu dikembalikan di respons |
| `X-Admin-Key` | `/api/v1/admin/*` | nilai `ADMIN_API_KEY` |

Di luar `/api/v1` (tanpa `X-Device-ID`): `GET /health`, `GET /healthz`, `GET /.well-known/jwks.json`.

### Format respons

```json
// sukses
{ "status": "success", "message": "...", "data": { ... } }

// error
{ "status": "error", "code": "validation_error", "message": "..." }
```

Setiap error membawa `code`. Error 500 selalu `internal_error` dengan pesan generik; detailnya
hanya ada di log server (cari lewat `request_id`).

### Data

- Waktu: RFC 3339, selalu UTC di server. `local_date` berformat `YYYY-MM-DD`, `local_label`
  berformat `HH:mm`.
- Id objek milik klien (`shared_items`, `occurrences`, `edit_proposals`, `canary_pings`): UUIDv7
  dibangkitkan klien. Id buatan server: UUIDv7.
- `user_id`/`patient_id` **selalu** diambil dari token, tidak pernah dipercaya dari body.

### Tingkat autentikasi

| Tingkat | Middleware | Berlaku untuk |
|---|---|---|
| Publik | `RequireDeviceID` | register, login, refresh |
| Bearer | + `RequireAuth` (JWT, tanpa DB) | `/me` (GET), `/observed*`, `/canary`, `/notification-templates`, `/auth/logout` |
| Bearer + sesi aktif | + `RequireActiveSession` (1 lookup DB) | semua aksi yang mengubah data atau memicu efek keluar |
| Admin | `RequireAdminKey` | `/api/v1/admin/*` |

Penjelasan lengkap di [auth.md §1.9](auth.md#19-revoke-tiga-lapis).

---

## Peta endpoint

| Method | Path | Auth | Dokumen |
|---|---|---|---|
| GET | `/health`, `/healthz` | – | – |
| GET | `/.well-known/jwks.json` | – | [auth](auth.md) |
| POST | `/api/v1/auth/register` | publik | [auth](auth.md) |
| POST | `/api/v1/auth/login` | publik | [auth](auth.md) |
| POST | `/api/v1/auth/refresh` | publik | [auth](auth.md) |
| POST | `/api/v1/auth/logout` | Bearer | [auth](auth.md) |
| POST | `/api/v1/auth/logout-all` | Bearer + sesi | [auth](auth.md) |
| POST | `/api/v1/auth/password` | Bearer + sesi | [auth §3.6](auth.md#36-ganti-password) (ganti password) |
| GET | `/api/v1/me` | Bearer | [auth §3.5](auth.md#35-get-me) (profil + status device) |
| DELETE | `/api/v1/me` | Bearer + sesi | [auth](auth.md) (hapus akun) |
| POST | `/api/v1/devices` | Bearer + sesi | [notification](notification.md) |
| POST | `/api/v1/devices/activate` | Bearer + sesi | [auth](auth.md) (hanya kalau tidak ada HP aktif lain) |
| POST | `/api/v1/devices/transfer` | Bearer + sesi | [auth §3.7](auth.md#37-pindah-hp) (HP baru minta pindah) |
| GET | `/api/v1/devices/transfer/incoming` | Bearer + sesi | [auth §3.7](auth.md#37-pindah-hp) (HP lama) |
| GET | `/api/v1/devices/transfer/:id` | Bearer + sesi | [auth §3.7](auth.md#37-pindah-hp) |
| POST | `/api/v1/devices/transfer/:id/approve` | Bearer + sesi | [auth §3.7](auth.md#37-pindah-hp) (HP asal) |
| POST | `/api/v1/devices/transfer/:id/reject` | Bearer + sesi | [auth §3.7](auth.md#37-pindah-hp) (HP asal) |
| POST | `/api/v1/devices/transfer/:id/cancel` | Bearer + sesi | [auth §3.7](auth.md#37-pindah-hp) (HP tujuan) |
| POST | `/api/v1/sync` | Bearer + sesi | [sync](sync.md) |
| POST | `/api/v1/links/invite` | Bearer + sesi | [family-link](family-link.md) |
| POST | `/api/v1/links/claim` | Bearer + sesi | [family-link](family-link.md) |
| POST | `/api/v1/links/approve` | Bearer + sesi | [family-link](family-link.md) |
| POST | `/api/v1/links/reject` | Bearer + sesi | [family-link](family-link.md) |
| POST | `/api/v1/links/revoke` | Bearer + sesi | [family-link](family-link.md) |
| POST | `/api/v1/links/level` | Bearer + sesi | [family-link](family-link.md) |
| POST | `/api/v1/links/upgrade` | Bearer + sesi | [manage](manage.md) |
| GET | `/api/v1/links/observers` | Bearer + sesi | [family-link](family-link.md) |
| GET | `/api/v1/observed` | Bearer | [family-link](family-link.md) |
| GET | `/api/v1/observed/:patient_id/today` | Bearer | [family-link](family-link.md) |
| GET | `/api/v1/observed/:patient_id/history` | Bearer | [family-link](family-link.md) |
| POST | `/api/v1/manage-pin` | Bearer + sesi | [manage](manage.md) |
| POST | `/api/v1/proposals` | Bearer + sesi | [manage](manage.md) |
| GET | `/api/v1/proposals/pending` | Bearer + sesi | [manage](manage.md) |
| PATCH | `/api/v1/proposals/:id` | Bearer + sesi | [manage](manage.md) |
| POST | `/api/v1/canary` | Bearer | [canary](canary.md) |
| GET | `/api/v1/notification-templates?channel=` | Bearer | [notification §10](notification.md#10-template-notifikasi) |
| GET | `/api/v1/admin/reliability` | Admin | [canary](canary.md) |
| GET | `/api/v1/admin/metrics` | Admin | [canary](canary.md) |

Endpoint uji coba FCM (`POST /api/v1/devices/:id/notifications`, `POST /api/send-notification`)
hanya terpasang kalau `ENABLE_DEBUG_ENDPOINTS=true` ([notification.md §7](notification.md#7-endpoint-uji-coba)).

**Rate limit** terpasang di `/auth/*`, `DELETE /me`, `POST /devices/transfer`, dan `/links/claim`
(lihat [routes.go](../internal/routes/routes.go)). Melewati batas → `429 rate_limited` dengan
header `Retry-After`. PIN Penanggung Jawab punya rate limit sendiri di DB ([manage.md](manage.md)).

---

## Proses latar belakang

Dijalankan sebagai goroutine di proses API yang sama ([cmd/api/main.go](../cmd/api/main.go)),
berhenti saat context dibatalkan.

| Proses | Interval | Tugas | Dokumen |
|---|---|---|---|
| Sweeper | 60 detik | dosis overdue → outbox MISSED/UNREMINDED; device diam > 12 jam → CONTACT_LOST | [notification](notification.md#4-sweeper) |
| Outbox worker | 10 detik | kirim FCM dari outbox; lease, backoff, berhenti setelah 12 percobaan | [notification](notification.md#5-outbox-worker) |
| Janitor | 5 menit | proposal > 48 jam → `expired`; akun yang dihapus > 30 hari → hapus permanen | [manage](manage.md), [auth](auth.md) |
| Rate limit GC | 10 menit | pangkas bucket memori yang menganggur (hanya tanpa Redis) | [auth](auth.md) |

---

## Migrasi

Semua lewat goose ([migrations/](../migrations/)), bukan `AutoMigrate`.

| Versi | Isi |
|---|---|
| 00001 | baseline: `users`, `devices`, `sessions`, `refresh_tokens` |
| 00002 | hapus tabel scaffold template |
| 00003 | `shared_items` |
| 00004 | `occurrences` + fungsi `occurrence_status()` |
| 00005 | hapus tabel latihan |
| 00006 | `users.horizon_until` |
| 00007 | `users.last_sync_at` |
| 00008 | `notification_outbox` |
| 00009 | `family_links` + `permission_audit` |
| 00010 | `canary_pings` |
| 00011 | `users.manage_pin_*`, `pin_attempts`, `edit_proposals` |
| 00012 | `family_links.last_viewed_at` |
| 00013 | `occurrences.swept_at` + index sweeper baru (termasuk SNOOZED) |
| 00014 | `devices.capabilities` |
| 00015 | `notification_outbox.abandoned_at`, `acknowledged_at`, `escalation_level` |
| 00016 | `permission_audit.proposal_id` |
| 00017 | `users.deleted_at` |
| 00018 | `canary_pings.fired_at`/`drift_ms` boleh NULL (kenari terlewat) |
| 00019 | `occurrences.sync_requested_at`, `no_report_at` + fungsi `reported_status()` (kesimpulan hanya dari data segar) |
| 00021 | `notification_templates` + seed semua teks notifikasi (push & local) |
| 00022 | `shared_items.priority` (`NORMAL`/`IMPORTANT`/`URGENT`) |

---

## Menjalankan dan menguji

```bash
cp .env.example .env       # lalu isi; DB_HOST/USER/PASSWORD/NAME wajib
make jwt-key               # sekali, membuat jwt_private.pem
make db-up                 # Postgres + Redis via docker compose
make migrate-up
make run                   # :8080
make test                  # test repository/scheduler/service-DB butuh database_app_kita_test
```

Variabel lingkungan dijelaskan di [.env.example](../.env.example). Server menolak start kalau
konfigurasi DB, key JWT, atau kredensial Firebase belum ada. Koleksi Postman di
[postman/](../postman/) belum memuat endpoint baru.

**Test integrasi** memakai helper bersama [internal/testdb](../internal/testdb/testdb.go):
koneksi ke `database_app_kita_test` (bisa diganti lewat `TEST_DB_*`), migrasi sampai versi
terakhir, dan transaksi yang di-rollback di akhir test. Kalau Postgres tidak bisa dijangkau dalam
3 detik, test di-skip, termasuk saat Docker Desktop di-pause.
