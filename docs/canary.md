# Alarm Kenari, Metrik, dan Observability

Dokumen ini menjelaskan metrik yang mengukur **aplikasinya**, bukan pasiennya: apakah alarm
benar-benar berbunyi di HP nyata (per merek), seberapa sering pengingat gagal tampil, dan seberapa
cepat keluarga dikabari. Termasuk endpoint admin dan observability dasar untuk Lampiran A
langkah 10. Acuan PRD: §8.6, §17, §20 (R1), Lampiran A #10.

**Ringkasan:**

- Klien memasang satu **alarm kenari** senyap per hari (inexact) dan melaporkannya ke
  `POST /api/v1/canary`: berbunyi (dengan `fired_at`) **atau terlewat** (`fired_at: null`).
- `GET /api/v1/admin/reliability` mengagregasi per merek: berapa persen kenari terjadwal yang
  berbunyi dalam **±2 menit**. Kenari yang tidak berbunyi ikut di penyebut.
- `GET /api/v1/admin/metrics` menghitung metrik Fase 2 di §17.
- Setiap request punya `X-Request-ID` dan satu baris log JSON.

---

## 1. Konsep

Metrik adherence mencampur dua hal: kegagalan aplikasi dan perilaku pasien. Kenari memisahkannya.
Ia tidak menampilkan apa pun ke pengguna dan hanya mencatat "saya berhasil bangun". Kalau
persentase kenari tepat waktu di Xiaomi rendah, masalahnya ada di aplikasi atau OEM, bukan di Ibu.

Target §17: **> 95% kenari berbunyi dalam ±2 menit**. Ini metrik terpenting di seluruh tabel,
dan dasar keputusan R1 ("alarm andal di HP OEM?").

**Kenapa kenari yang terlewat wajib dilaporkan.** Kalau hanya kenari yang berbunyi yang tercatat,
HP yang membunuh aplikasi tidak pernah muncul di data, dan persentase tepat waktu terlihat bagus
justru di merek yang paling bermasalah. Kenari terlewat dihitung sebagai gagal.

---

## 2. Skema database

Migrasi: [00010](../migrations/00010_create_canary_pings.sql),
[00018](../migrations/00018_canary_missed.sql).

```
canary_pings  id (dari klien), user_id → users, scheduled_at, fired_at (NULL = terlewat),
              drift_ms (NULL = terlewat), manufacturer, android_version, app_version, created_at
```

Tabel ini tidak ada di §5.2 PRD, tapi dibutuhkan untuk `/admin/reliability`. Isinya tidak memuat
data medis.

| Index | Kenapa |
|---|---|
| `idx_canary_scheduled (scheduled_at)` | agregasi per rentang jadwal |
| `idx_canary_created`, `idx_canary_manufacturer` | dari migrasi awal |

---

## 3. Implementasi

| File | Tanggung jawab |
|---|---|
| [internal/handler/canary_handler.go](../internal/handler/canary_handler.go) | `Ingest`, `Reliability` |
| [internal/service/canary_service.go](../internal/service/canary_service.go) | Validasi, drift, normalisasi label, ambang ±2 menit |
| [internal/repository/canary_repository.go](../internal/repository/canary_repository.go) | Upsert idempoten, agregasi `COUNT(*) FILTER (...)` |
| [internal/handler/admin_handler.go](../internal/handler/admin_handler.go), [internal/service/metrics_service.go](../internal/service/metrics_service.go), [internal/repository/metrics_repository.go](../internal/repository/metrics_repository.go) | `/admin/metrics` |
| [internal/middleware/admin.go](../internal/middleware/admin.go) | `RequireAdminKey`, fail-closed |
| [internal/middleware/observability.go](../internal/middleware/observability.go) | `RequestID`, `AccessLog`, `Recover` |

Label merek dan versi dinormalisasi (trim + lowercase, kosong jadi `unknown`).

---

## 4. Kontrak API

### 4.1 Laporkan kenari

```http
POST /api/v1/canary
Authorization: Bearer <access_token>
X-Device-ID: <uuid>

{
  "id": "0192f0b2-...",
  "scheduled_at": "2026-10-14T03:00:00Z",
  "fired_at": "2026-10-14T03:00:41Z",
  "manufacturer": "Xiaomi",
  "android_version": "14",
  "app_version": "1.2.0"
}
```

```json
// 202
{ "status": "success" }
```

- `fired_at: null` (atau tidak dikirim) = kenari **terlewat**. Hanya boleh untuk kenari yang
  `scheduled_at`-nya sudah lewat; selain itu `400`.
- Idempoten per `id`. Satu-satunya pembaruan yang diterima: laporan terlewat yang belakangan
  ternyata berbunyi terlambat (`fired_at` diisi). Laporan berbunyi tidak pernah ditimpa jadi
  terlewat.
- `user_id` dari token. Tidak butuh sesi aktif.
- Error: `400 validation_error`, `400 invalid_body`, `401` auth.

### 4.2 Keandalan per merek (admin)

```http
GET /api/v1/admin/reliability?days=7
X-Admin-Key: <ADMIN_API_KEY>
```

```json
{
  "status": "success",
  "data": [
    { "manufacturer": "samsung", "total": 140, "on_time": 136, "late": 2, "missed": 2, "on_time_percent": 97.14 },
    { "manufacturer": "xiaomi",  "total": 98,  "on_time": 71,  "late": 6, "missed": 21, "on_time_percent": 72.45 }
  ]
}
```

- Rentang berdasarkan `scheduled_at` (kapan kenari seharusnya berbunyi), `days` 1–365, default 7.
- `on_time_percent = on_time / total × 100`, dengan `total` = semua kenari terjadwal.
- Tidak butuh `X-Device-ID`.

### 4.3 Metrik produk §17 (admin)

```http
GET /api/v1/admin/metrics?days=7
X-Admin-Key: <ADMIN_API_KEY>
```

```json
{
  "status": "success",
  "data": {
    "since": "2026-10-07T10:00:00Z",
    "doses": { "closed": 420, "unreminded": 9, "no_report": 6, "unreminded_percent": 2.17 },
    "observer_alerts": { "total": 31, "unreminded": 9, "unreminded_percent": 29.03, "no_report": 4,
                         "delay_p50_sec": 74, "delay_p95_sec": 410 },
    "proposals": { "total": 12, "confirmed_within_48h": 11, "confirmed_percent": 91.67 }
  }
}
```

| Angka | Metrik §17 | Target | Cara hitung |
|---|---|---|---|
| `doses.unreminded_percent` | % dosis UNREMINDED | < 5% | dari dosis yang jendelanya sudah tutup dalam periode dan statusnya sudah diketahui (`closed − no_report`). Status dari `reported_status()`: dosis yang datanya belum naik bukan bukti pengingat gagal |
| `doses.no_report` | dosis yang HP-nya belum mengirim kabar sejak jendela tutup | — | kalau tinggi, banyak HP Patient offline atau tidak menjawab `sync_request` |
| `observer_alerts.delay_p50_sec` / `p95` | delay kabar pertama ke Observer | < 15 menit | `sent_at − (due_at + window_min)` untuk kabar pertama yang terkirim: MISSED, UNREMINDED, NO_REPORT. Kabar susulan (`LATE_REPORT`) tidak dihitung |
| `observer_alerts.no_report` | kabar "belum ada kabar" ke Observer | turun | |
| `observer_alerts.unreminded_percent` | % alert Observer bertipe UNREMINDED | turun | |
| `proposals.confirmed_percent` | % proposal dikonfirmasi dalam 48 jam | > 80% | `applied`/`rejected` ≤ 48 jam dibagi `applied` + `rejected` + `expired`; `cancelled` (revoke) tidak dihitung |

Metrik Fase 1 di §17 (retensi, waktu tambah obat, onboarding izin) diukur di klien, bukan di sini.

### 4.4 Kunci admin

`ADMIN_API_KEY` kosong → semua akses `403 admin_forbidden` (fail-closed). Perbandingan memakai
`subtle.ConstantTimeCompare`. Route admin dipasang sebelum middleware `X-Device-ID`, jadi
pemanggilnya (curl, dashboard) tidak perlu berpura-pura jadi instalasi aplikasi.

---

## 5. Observability

Dipasang global di [cmd/api/main.go](../cmd/api/main.go), berurutan:

1. **`RequestID`**: memakai `X-Request-ID` dari klien kalau ada (≤ 64 karakter), atau membuat UUID
   baru. Nilainya dikembalikan di header respons.
2. **`Recover`**: panic di handler jadi `500 internal_error`, dicatat dengan `request_id`.
3. **`AccessLog`**: satu baris JSON per request.

```json
{"time":"...","level":"INFO","msg":"http","request_id":"7f1c...","method":"POST","path":"/api/v1/sync","status":200,"dur_ms":34}
```

- Semua log runtime memakai `slog` (JSON). Error 500 dicatat dengan `scope`, `request_id`, dan
  error aslinya; klien hanya menerima pesan generik.
- Logger GORM hanya mencatat query lambat (> 200 ms) dan error sungguhan. "Record not found"
  bukan error.
- Header `Authorization` dan body tidak pernah ikut tercatat.

Klien Android sebaiknya mengirim `X-Request-ID` sendiri dan mencatatnya di log lokal, supaya
laporan "alarmnya tidak bunyi" lewat WhatsApp bisa dicocokkan ke baris log server.

---

## 6. Panduan klien Android

1. Jadwalkan satu kenari per hari di jam yang tidak mengganggu, memakai alarm **inexact** (§8.6).
   Simpan `id` (UUIDv7) dan `scheduled_at` di Room **saat menjadwalkan**.
2. Saat berbunyi: catat `fired_at`, `Build.MANUFACTURER`, `Build.VERSION.RELEASE`, versi app. Jangan
   menampilkan apa pun.
3. Saat app dibuka atau WorkManager berjalan: kenari yang sudah lewat lebih dari ±2 jam dari
   jadwal tapi belum berbunyi → laporkan dengan `fired_at: null`. Kalau belakangan ternyata
   berbunyi, kirim ulang id yang sama dengan `fired_at`.
4. Kirim lewat WorkManager saat online. Retry aman karena idempoten.

---

## 7. Pengujian

| Test | Membuktikan |
|---|---|
| `service/canary_service_test.go` | drift, normalisasi label, input buruk ditolak, kenari terlewat tersimpan tanpa drift, "terlewat" sebelum jatuh tempo ditolak, ambang ±2 menit |
| `repository/canary_repository_test.go` | agregasi per merek dengan on_time / late / missed (kenari terlewat menurunkan persentase); laporan terlewat bisa diperbarui jadi berbunyi, tidak sebaliknya |
| `repository/metrics_repository_test.go` | keempat metrik §17 di jendela waktu terisolasi |
| `routes/routes_test.go` | admin tanpa `X-Device-ID` → 200 dengan kunci, 403 tanpa kunci |

---

## 8. Kesesuaian dengan PRD v2

| Aturan PRD | Status |
|---|---|
| Kenari mencatat jadwal, bunyi, merek, versi (§8.6) | ✅ |
| Kenari yang tidak berbunyi ikut dihitung (§17) | ✅ |
| `/v1/admin/reliability` punya angka per merek (Lampiran A #10) | ✅ |
| Ambang ±2 menit (§17) | ✅ |
| Metrik Fase 2 lain di §17 | ✅ `/admin/metrics` |
| Admin tidak terbuka tanpa konfigurasi | ✅ fail-closed |
| `slog` + korelasi request (Lampiran A #10) | ✅ |
