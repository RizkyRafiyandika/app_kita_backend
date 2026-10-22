# Notifikasi: Device, Sweeper, dan Outbox

Dokumen ini menjelaskan bagaimana server menyimpulkan bahwa sebuah dosis terlewat atau sebuah HP
diam, lalu memberi tahu keluarga lewat FCM. Acuan PRD: §5.2, §9.4, §12.5, §13.3, §14.10.

**Ringkasan:**

- **Device** mendaftarkan token FCM dan `capabilities` lewat `POST /api/v1/devices`. Satu token
  hanya boleh dimiliki satu device, dan satu akun hanya punya satu device **aktif** (§12.4).
- **Sweeper** (setiap 60 detik) menimbang setiap dosis yang jendelanya sudah lewat **tepat
  sekali**, dan mencari HP yang diam lebih dari 12 jam. Hasilnya ditulis sebagai **niat kirim** di
  `notification_outbox`, dalam satu transaksi.
- **Outbox worker** (setiap 10 detik) mengirim FCM **di luar transaksi**, dengan lease, retry,
  backoff, dan batas percobaan.
- Pesan membedakan tiga bentuk diam (§9.4). Hanya `MISSED` yang menyebut dosis belum ditandai,
  dan itu pun bukan tuduhan "belum minum".

---

## Daftar isi

1. [Konsep](#1-konsep)
2. [Skema database](#2-skema-database)
3. [Device dan token FCM](#3-device-dan-token-fcm)
4. [Sweeper](#4-sweeper)
5. [Outbox worker](#5-outbox-worker)
6. [Payload FCM untuk Android](#6-payload-fcm-untuk-android)
7. [Endpoint uji coba](#7-endpoint-uji-coba)
8. [Pengujian](#8-pengujian)
9. [Kesesuaian dengan PRD v2](#9-kesesuaian-dengan-prd-v2)

---

## 1. Konsep

### 1.1 Tiga bentuk diam (§9.4)

| Keadaan | Penyebab | Tingkat | Pesan ke Observer |
|---|---|---|---|
| `MISSED` | Alarm tampil (`delivery_state = SHOWN`), tidak ada aksi | dosis | "Ibu belum menandai obat jam 07:00." |
| `UNREMINDED` | Alarm gagal tampil | dosis | "Pengingat di HP Ibu gagal muncul jam 07:00." |
| `CONTACT_LOST` | HP aktif tidak mengirim kabar > 12 jam | device | "HP Ibu belum mengirim kabar lebih dari 12 jam." |

"Ibu" adalah `display_name` Patient; kalau kosong, dipakai "keluarga kamu". `UNREMINDED` adalah
**masalah aplikasi**, bukan kelalaian Patient.

### 1.2 Kapan server boleh menyimpulkan

Sweeper hanya menyimpulkan kalau **semua** syarat ini terpenuhi:

| Syarat | Kenapa |
|---|---|
| `due_at < users.horizon_until` | Di luar horizon, server tidak tahu apakah memang tidak ada jadwal atau jadwalnya belum naik (§9.4) |
| Device asal occurrence punya capability `delivery_state` | App versi lama yang belum mencatat `delivery_state` dengan benar tidak boleh menghasilkan tuduhan (§9.4) |
| `notify_observer = true` | Patient memilih dosis itu tidak dikabarkan (§5.2) |
| Jendela tutup dalam 24 jam terakhir | Riwayat lama dari unggah awal (§14.6) tidak boleh membanjiri keluarga |
| Patient punya Observer aktif | Tidak ada yang perlu dikabari |

Occurrence yang gagal syarat 2–4 tetap **ditimbang** (`swept_at` diisi) supaya tidak dibaca
ulang, tapi tidak dikabarkan.

### 1.3 Outbox transaksional (§13.3)

FCM dan Postgres tidak bisa di-commit atomik. Kalau kirim dulu baru tulis, crash di tengah
membuat notifikasi terkirim dua kali. Kalau tulis dulu baru kirim, FCM yang gagal membuat
notifikasi hilang. Solusinya dua langkah:

```
Sweeper  ─── transaksi DB ─────► notification_outbox   (niat kirim, atomik dengan pembacaannya)
Worker   ─── di luar transaksi ─► FCM                  (lease + retry + backoff sampai selesai)
```

`dedupe_key UNIQUE` membuat penulisan ganda untuk kejadian yang sama ditolak DB.

---

## 2. Skema database

Migrasi: [00001](../migrations/00001_baseline_auth_schema.sql) (`devices`),
[00008](../migrations/00008_create_notification_outbox.sql),
[00013](../migrations/00013_add_occurrence_swept_at.sql),
[00014](../migrations/00014_add_device_capabilities.sql),
[00015](../migrations/00015_outbox_abandon_and_escalation.sql).

```
devices              id (dari klien), user_id → users, fcm_token, app_version,
                     notif_enabled, exact_alarm_allowed, capabilities text[],
                     is_active, last_seen_at
occurrences          + swept_at
notification_outbox  id, target_user_id (tanpa FK), payload jsonb, dedupe_key UNIQUE,
                     attempts, send_after, sent_at, abandoned_at, last_error, created_at,
                     acknowledged_at, escalation_level (cadangan §22, belum dipakai)
```

| Objek | Kenapa |
|---|---|
| `idx_device_token` UNIQUE `(fcm_token) WHERE fcm_token IS NOT NULL` | Tanpa ini, alert bisa mendarat di HP bekas milik orang lain |
| `idx_occ_sweep (due_at) WHERE outcome IN ('NONE','SNOOZED') AND swept_at IS NULL` | Menyusut seiring occurrence ditimbang |
| `notification_outbox.target_user_id` tanpa FK | Outbox tidak ikut terhapus kalau user dihapus sebelum terkirim |
| `idx_outbox_pending (send_after) WHERE sent_at IS NULL AND abandoned_at IS NULL` | Index worker |

---

## 3. Device dan token FCM

### 3.1 Peta file

| File | Tanggung jawab |
|---|---|
| [internal/handler/device_handler.go](../internal/handler/device_handler.go) | HTTP `POST /devices` |
| [internal/service/device_service.go](../internal/service/device_service.go) | `user_id`/`device_id` dari sesi, validasi capabilities |
| [internal/repository/device_repository.go](../internal/repository/device_repository.go) | Upsert, pindahkan token dari pemilik lama, cari device aktif / diam |
| [internal/model/device.go](../internal/model/device.go), [string_array.go](../internal/model/string_array.go) | Model; `StringArray` untuk kolom `text[]` |
| [internal/notifier/](../internal/notifier/) | Interface `Notifier` + implementasi FCM |

### 3.2 Kontrak

```http
POST /api/v1/devices
Authorization: Bearer <access_token>
X-Device-ID: <uuid instalasi>

{
  "fcm_token": "dX3k...:APA91b...",
  "app_version": "1.2.0",
  "notif_enabled": true,
  "exact_alarm_allowed": false,
  "capabilities": ["delivery_state"]
}
```

```json
{
  "status": "success",
  "message": "Device berhasil didaftarkan",
  "data": {
    "id": "0191a3b4-0000-7000-8000-000000000004",
    "user_id": "01a0e77c-...",
    "app_version": "1.2.0",
    "notif_enabled": true,
    "exact_alarm_allowed": false,
    "capabilities": ["delivery_state"],
    "is_active": true,
    "last_seen_at": "2026-10-14T07:00:00Z"
  }
}
```

- Device yang diperbarui **selalu** device milik sesi (`did` di token).
- `capabilities`: maksimal 32, masing-masing `[a-z0-9_]{1,32}`, duplikat dibuang. Nilai yang
  dikenal server: `delivery_state`.
- `is_active` di respons adalah status sebenarnya. Endpoint ini **tidak** mengaktifkan device;
  status aktif hanya diatur oleh login dan `POST /devices/activate`
  ([auth.md](auth.md#5-panduan-klien-android)).
- `fcm_token` kosong diterima; `fcm_token` tidak pernah dikembalikan di respons.
- Kalau token yang sama sebelumnya milik device lain, token dilepas dari device lama dulu.
- Butuh sesi aktif.

**Kapan klien memanggil:** setelah login/register, setiap app dibuka, setiap `onNewToken`, dan
setiap izin notifikasi/alarm berubah.

**Hanya device aktif yang menerima push.** Logout dan "pindahkan ke HP lain" sama-sama melepas
`fcm_token` dan menonaktifkan device lama.

---

## 4. Sweeper

File: [internal/scheduler/sweeper.go](../internal/scheduler/sweeper.go). Dijalankan dari
[cmd/api/main.go](../cmd/api/main.go) setiap 60 detik.

### 4.1 Satu tick

```
BEGIN
  ── Bagian 1: dosis overdue ──
  SELECT ... occurrence_status(...) AS status, '<delivery_state>' = ANY(device.capabilities)
    FROM occurrences JOIN users LEFT JOIN devices(origin_device)
    WHERE outcome IN ('NONE','SNOOZED') AND swept_at IS NULL
      AND due_at + window_min < now AND due_at < users.horizon_until
    ORDER BY due_at LIMIT 500
    FOR UPDATE OF occurrences SKIP LOCKED
  untuk tiap kandidat dengan status MISSED / UNREMINDED:
    tandai untuk swept_at
    lewati kalau: notify_observer=false | tanpa capability | jendela tutup > 24 jam lalu
    untuk tiap Observer aktif (di-cache per patient per tick):
      INSERT outbox  dedupe_key = "<occurrence_id>:<observer_id>:<status>"  ON CONFLICT DO NOTHING
  UPDATE occurrences SET swept_at = now WHERE id IN (...)

  ── Bagian 2: device diam ──
  SELECT devices WHERE is_active AND last_seen_at < now - 12 jam
                   AND user_id punya family_link aktif sebagai patient
  untuk tiap device, untuk tiap Observer:
      INSERT outbox  dedupe_key = "contact_lost:<device_id>:<observer_id>:<YYYY-MM-DD UTC>"
COMMIT
```

- Status diambil dari `occurrence_status()`. Logika status tidak ditulis ulang di Go (P5).
- Kandidat yang statusnya masih `PENDING` menurut jam DB (beda jam aplikasi dan DB) dibiarkan
  untuk tick berikutnya.
- Sisa antrean di atas 500 diambil tick berikutnya.
- `SKIP LOCKED` membuat dua instance yang berjalan bersamaan tidak menimbang occurrence yang sama.
- Hitungan yang dicatat di log hanya notifikasi **baru** (yang ditolak dedupe tidak dihitung).
- Jam bisa disuntik lewat `SetNow` untuk test.

### 4.2 Penyimpangan dari teks PRD

PRD menulis `outcome = 'NONE'`. Sweeper juga menimbang `SNOOZED`, karena dosis yang ditunda lalu
dibiarkan diturunkan `occurrence_status()` menjadi MISSED/UNREMINDED, dan keluarga harus tetap
dikabari.

### 4.3 Batasan yang diketahui

Sweeper menyimpulkan dari data yang sudah naik. HP yang offline setelah alarm tampil, lalu
dosisnya ditandai saat masih offline, bisa menghasilkan kabar MISSED yang keliru. Lihat
[prd-v2-audit.md §5.1](prd-v2-audit.md#51-pertanyaan-desain-untuk-prd).

---

## 5. Outbox worker

File: [internal/scheduler/outbox_worker.go](../internal/scheduler/outbox_worker.go),
[internal/repository/outbox_repository.go](../internal/repository/outbox_repository.go).
Dijalankan setiap 10 detik, batch 50.

```
klaim (satu statement atomik):
  UPDATE notification_outbox SET send_after = now + 2 menit        ← lease
  WHERE id IN (SELECT ... WHERE sent_at IS NULL AND abandoned_at IS NULL AND send_after <= now
               ORDER BY send_after LIMIT 50 FOR UPDATE SKIP LOCKED)
  RETURNING *
untuk tiap baris:
  device = device AKTIF target dengan fcm_token
  ├─ tidak ada device/token            → gagal sementara
  └─ kirim FCM
       ├─ sukses                        → sent_at = now
       ├─ token mati                    → hapus fcm_token dari devices, sent_at = now
       └─ gagal lain                    → gagal sementara
gagal sementara:
  percobaan ke-12                       → abandoned_at = now (berhenti)
  selain itu                            → attempts++, last_error, send_after = now + backoff
```

- **Lease:** baris yang diklaim tidak terlihat worker lain selama 2 menit. Kalau worker mati
  sebelum selesai, baris itu otomatis diklaim ulang setelah lease habis.
- **Backoff:** `1m × 2^attempts`, maksimal 30 menit. 12 percobaan ≈ 4 jam. Kabar dosis yang lebih
  tua dari itu sudah basi.
- "Token mati" = FCM membalas `UNREGISTERED` atau `SENDER_ID_MISMATCH`. `INVALID_ARGUMENT` tidak
  dianggap token mati.

---

## 6. Payload FCM untuk Android

Setiap pesan dikirim dengan `notification` (title/body) **dan** `data`, prioritas Android `high`.
Klien membedakan jenis lewat `data.type`:

| `data.type` | Field `data` lain | Penerima | Pemicu |
|---|---|---|---|
| `MISSED` | `occurrence_id`, `patient_id` | Observer | sweeper |
| `UNREMINDED` | `occurrence_id`, `patient_id` | Observer | sweeper |
| `CONTACT_LOST` | `device_id`, `patient_id`, `last_seen_at` | Observer | sweeper |
| `link_claimed` | `link_id` | Patient | kode undangan diklaim ([family-link.md](family-link.md)) |
| `observer_deleted` | `link_id` | Patient | Observer menghapus akunnya ([auth.md](auth.md)) |
| `edit_proposal` | `proposal_id` | Patient | proposal baru ([manage.md](manage.md)) |
| `edit_proposal_result` | `proposal_id`, `patient_id`, `status` | Penanggung Jawab | proposal diterapkan/ditolak/kedaluwarsa |

Saran untuk klien:

- `MISSED`/`UNREMINDED`/`CONTACT_LOST` → buka layar Observer untuk `patient_id`, lalu panggil
  `GET /observed/:patient_id/today`.
- `link_claimed` → buka layar persetujuan (`GET /links/observers`).
- `edit_proposal` → `GET /proposals/pending`.
- `CONTACT_LOST`: format `last_seen_at` di zona Observer ("sejak kemarin 17.00").
- Tampilan `UNREMINDED` wajib berbeda dari `MISSED`: warna, ikon, dan teks (§16.1).

---

## 7. Endpoint uji coba

Hanya terpasang kalau `ENABLE_DEBUG_ENDPOINTS=true` (default mati). Tanpa itu keduanya `404`.

| Method | Path | Catatan |
|---|---|---|
| POST | `/api/v1/devices/:id/notifications` | Kirim `{title, body}` ke device milik sendiri |
| POST | `/api/send-notification` | Kirim ke token FCM mentah. **Jangan pernah aktifkan di server**: user mana pun yang login bisa memakai kredensial Firebase server untuk push ke token apa saja |

Kode error: `400 validation_error`/`fcm_invalid_argument`, `404 device_not_found`,
`410 token_gone`, `422 device_no_token`, `502 fcm_error`.

---

## 8. Pengujian

| Test | Membuktikan |
|---|---|
| `scheduler/sweeper_test.go` | MISSED per Observer dengan nama Patient; UNREMINDED; tanpa Observer → tanpa outbox; idempoten; ditimbang sekali (`swept_at`, bahkan setelah outbox dihapus); SNOOZED dikabarkan; `notify_observer=false`, tanpa capability, dan dosis > 24 jam ditimbang tanpa dikabarkan; CONTACT_LOST |
| `scheduler/outbox_worker_test.go` | sukses, token mati, error sementara → backoff, tanpa device → backoff, percobaan ke-12 → abandoned |
| `repository/outbox_repository_test.go` | enqueue idempoten (`inserted=false` untuk duplikat), lease klaim, baris abandoned tidak diklaim lagi |
| `repository/occurrence_repository_test.go` | `ClaimOverdue`: NONE + SNOOZED masuk, TAKEN / belum jatuh tempo / sudah di-sweep / di luar horizon tidak; status dan `can_report` dari SQL |
| `service/notification_service_test.go` | registrasi device, capabilities (dedupe + validasi), kirim uji |

Verifikasi Lampiran A #7 ("HP asli berdering karena kodemu") tetap manual: daftarkan HP asli
dengan `capabilities: ["delivery_state"]`, buat occurrence overdue dengan Observer aktif, tunggu
satu tick sweeper + satu tick worker.

---

## 9. Kesesuaian dengan PRD v2

| Aturan PRD | Status |
|---|---|
| Ticker 60 detik di proses API, jam disuntik (§12.5) | ✅ |
| Horizon guard (§9.4, §14.10) | ✅ |
| `capabilities`: tidak menyimpulkan untuk app yang belum mendukung (§9.4) | ✅ |
| MISSED vs UNREMINDED dari fungsi status (§6.1, §9.4) | ✅ |
| `CONTACT_LOST` > 12 jam (§9.4) | ✅ |
| Hanya yang belum pernah dinotifikasikan (§12.5) | ✅ `swept_at` |
| `FOR UPDATE SKIP LOCKED` (§12.5) | ✅ sweeper dan klaim outbox |
| `notify_observer` (§5.2) | ✅ |
| Outbox dalam transaksi yang sama, worker terpisah, retry + backoff (§14.10) | ✅ plus lease dan batas percobaan |
| `dedupe_key = occurrence + observer + jenis` (§14.10) | ✅ |
| Token mati → hapus `devices.fcm_token` (§14.10) | ✅ |
| `fcm_token` unik (§5.2) | ✅ |
| Satu perangkat aktif per Patient (§12.4) | ✅ |
| Kolom cadangan eskalasi (§22) | ✅ |
