# Notifikasi: Device, Sweeper, dan Outbox

Dokumen ini menjelaskan bagaimana server menyimpulkan bahwa sebuah dosis terlewat atau sebuah HP
diam, lalu memberi tahu keluarga lewat FCM. Acuan PRD: §5.2, §9.4, §12.5, §13.3, §14.10.

**Ringkasan:**

- **Device** mendaftarkan token FCM dan `capabilities` lewat `POST /api/v1/devices`. Satu token
  hanya boleh dimiliki satu device, dan satu akun hanya punya satu device **aktif** (§12.4).
- **Sweeper** (setiap 60 detik) menimbang setiap dosis yang jendelanya sudah lewat **tepat
  sekali**, dan mencari HP yang diam lebih dari 12 jam. Hasilnya ditulis sebagai **niat kirim** di
  `notification_outbox`, dalam satu transaksi.
- **Hanya menyimpulkan dari data segar.** MISSED/UNREMINDED hanya dikabarkan kalau HP Patient
  sudah sync **sesudah** jendela tutup. Kalau belum, sweeper meminta HP sync lewat FCM; tanpa
  jawaban dalam 10 menit keluarga menerima "belum ada kabar" (bukan tuduhan), lalu **kabar
  susulan** saat datanya masuk.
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
10. [Template notifikasi](#10-template-notifikasi)

---

## 1. Konsep

### 1.1 Bentuk diam (§9.4)

| Keadaan | Penyebab | Tingkat | Pesan ke Observer |
|---|---|---|---|
| `MISSED` | Alarm tampil (`delivery_state = SHOWN`), tidak ada aksi, **data segar** | dosis | "Ibu belum menandai obat jam 07:00." |
| `UNREMINDED` | Alarm gagal tampil, **data segar** | dosis | "Pengingat di HP Ibu gagal muncul jam 07:00." |
| `NO_REPORT` | Jendela tutup, HP belum mengirim kabar sejak itu | dosis | "Belum ada kabar dari HP Ibu untuk obat jam 07:00. Mungkin HP-nya sedang offline; kabar menyusul saat tersambung." |
| `CONTACT_LOST` | HP aktif tidak mengirim kabar > 12 jam | device | "HP Ibu belum mengirim kabar lebih dari 12 jam." |

"Ibu" adalah `display_name` Patient; kalau kosong, dipakai "keluarga kamu". `UNREMINDED` adalah
**masalah aplikasi**, bukan kelalaian Patient. `NO_REPORT` berarti server **belum tahu**; ia
selalu diikuti kabar susulan (`LATE_REPORT`) begitu datanya masuk, kecuali sudah lewat 24 jam.

### 1.2 Kapan server boleh menyimpulkan

Sweeper hanya menyimpulkan kalau **semua** syarat ini terpenuhi:

| Syarat | Kenapa |
|---|---|
| `due_at < users.horizon_until` | Di luar horizon, server tidak tahu apakah memang tidak ada jadwal atau jadwalnya belum naik (§9.4) |
| Device asal occurrence punya capability `delivery_state` | App versi lama yang belum mencatat `delivery_state` dengan benar tidak boleh menghasilkan tuduhan (§9.4) |
| `notify_observer = true` | Patient memilih dosis itu tidak dikabarkan (§5.2) |
| Jendela tutup dalam 24 jam terakhir | Riwayat lama dari unggah awal (§14.6) tidak boleh membanjiri keluarga |
| Patient punya Observer aktif | Tidak ada yang perlu dikabari (dan HP tidak perlu dibangunkan) |
| `users.last_sync_at ≥ due_at + window_min` (data segar) | Lihat §1.3. Kalau tidak terpenuhi, yang dikabarkan `NO_REPORT`, bukan MISSED/UNREMINDED |

Occurrence yang gagal syarat 2–5 tetap **ditimbang** (`swept_at` diisi) supaya tidak dibaca
ulang, tapi tidak dikabarkan.

### 1.3 Data segar, minta sync, kabar susulan (P2)

Server hanya tahu apa yang sudah naik. Tanpa aturan ini, HP yang offline setelah alarm tampil
lalu dosisnya ditandai TAKEN tetap terlihat `outcome = NONE` di server, dan keluarga menerima
"Ibu belum menandai obat" -- tuduhan palsu.

**Data segar** = HP Patient sudah sync sesudah jendela tutup (`users.last_sync_at ≥ due_at +
window_min`). Setiap sync membawa semua perubahan lokal yang belum naik, dan hanya device aktif
yang boleh sync, jadi status dosis itu di server adalah yang terbaru. Aturan ini ditulis sekali di
fungsi SQL `reported_status()`, yang membungkus `occurrence_status()` dan memberi `NO_REPORT`
selama data belum segar. Sweeper, layar Observer, dan metrik memakai fungsi yang sama.

```
jendela tutup
 ├─ data segar                    → MISSED / UNREMINDED (atau tidak ada apa-apa kalau ditandai)
 └─ data basi
      ├─ FCM data message sync_request ke HP Patient (TTL 10 menit)      sync_requested_at
      ├─ HP menjawab (sync, walau kosong) → data segar → simpulkan seperti biasa
      └─ 10 menit tanpa jawaban → NO_REPORT ke Observer                    no_report_at
           └─ data akhirnya masuk (≤ 24 jam) → LATE_REPORT (status sebenarnya) ke Observer
```

Waktu dari jendela tutup sampai kabar pertama: ≤ 1 tick + 10 menit + 1 tick ≈ 12 menit, tetap di
bawah target §17 (< 15 menit). HP yang online menjawab dalam hitungan detik, jadi `NO_REPORT`
praktis hanya muncul untuk HP yang benar-benar offline.

Tiga dosis yang jendelanya tutup di menit yang sama cukup satu `sync_request`. `sync_request`
tidak dikirim kalau Patient tidak punya Observer aktif.

### 1.4 Outbox transaksional (§13.3)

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
[00015](../migrations/00015_outbox_abandon_and_escalation.sql),
[00019](../migrations/00019_add_report_freshness.sql),
[00024](../migrations/00024_create_device_transfers.sql).

```
devices              id (dari klien), user_id → users, fcm_token, app_version,
                     notif_enabled, exact_alarm_allowed, capabilities text[],
                     is_active, last_seen_at, device_name
occurrences          + swept_at, sync_requested_at, no_report_at   (diisi sweeper, bukan klien)
notification_outbox  id, target_user_id (tanpa FK), target_device_id (tanpa FK, opsional),
                     payload jsonb, dedupe_key UNIQUE,
                     attempts, send_after, sent_at, abandoned_at, last_error, created_at,
                     acknowledged_at, escalation_level (cadangan §22, belum dipakai)
```

| Objek | Kenapa |
|---|---|
| `idx_device_token` UNIQUE `(fcm_token) WHERE fcm_token IS NOT NULL` | Tanpa ini, alert bisa mendarat di HP bekas milik orang lain |
| `idx_occ_sweep (due_at) WHERE outcome IN ('NONE','SNOOZED') AND swept_at IS NULL` | Menyusut seiring occurrence ditimbang |
| `idx_occ_awaiting_report (due_at) WHERE no_report_at IS NOT NULL AND swept_at IS NULL` | Dosis yang menunggu kabar susulan; kecil |
| `reported_status(outcome, delivery_state, due_at, window_min, last_sync_at)` | `occurrence_status()` + kesegaran data; satu-satunya tempat aturan `NO_REPORT` |
| `notification_outbox.target_user_id` tanpa FK | Outbox tidak ikut terhapus kalau user dihapus sebelum terkirim |
| `notification_outbox.target_device_id` | Push ke **HP tertentu**, walau nonaktif: permintaan pindah ke HP lama dan "akunmu dipindahkan" ([auth.md §1.11](auth.md#111-satu-perangkat-aktif-per-akun)). `NULL` = device aktif seperti biasa |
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
  "capabilities": ["delivery_state"],
  "device_name": "Samsung A14"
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
  status aktif hanya diatur oleh login, pindah HP (`/devices/transfer`), dan `POST
  /devices/activate` ([auth.md §1.11](auth.md#111-satu-perangkat-aktif-per-akun)).
- `device_name` opsional (maks. 64 karakter, dipotong), dipakai di dialog dan push pindah HP. Tidak
  dikirim = nama lama tetap.
- `fcm_token` kosong diterima; `fcm_token` tidak pernah dikembalikan di respons.
- Kalau token yang sama sebelumnya milik device lain, token dilepas dari device lama dulu.
- Butuh sesi aktif.

**Kapan klien memanggil:** setelah login/register, setiap app dibuka, setiap `onNewToken`, dan
setiap izin notifikasi/alarm berubah.

**Hanya device aktif yang menerima push**, kecuali baris outbox ber-`target_device_id`. Logout
melepas `fcm_token` dan menonaktifkan device. Pindah HP menonaktifkan HP lama tapi `fcm_token`-nya
baru dilepas worker **setelah** push "akunmu dipindahkan" terkirim (§5).

---

## 4. Sweeper

File: [internal/scheduler/sweeper.go](../internal/scheduler/sweeper.go). Dijalankan dari
[cmd/api/main.go](../cmd/api/main.go) setiap 60 detik.

### 4.1 Satu tick

```
BEGIN
  ── Bagian 1: dosis overdue ──
  SELECT ... reported_status(..., users.last_sync_at) AS status,
             '<delivery_state>' = ANY(device.capabilities)
    FROM occurrences JOIN users LEFT JOIN devices(origin_device)
    WHERE outcome IN ('NONE','SNOOZED') AND swept_at IS NULL AND no_report_at IS NULL
      AND due_at + window_min < now AND due_at < users.horizon_until
    ORDER BY due_at LIMIT 500
    FOR UPDATE OF occurrences SKIP LOCKED
  untuk tiap kandidat dengan status MISSED / UNREMINDED / NO_REPORT:
    notify_observer=false | tanpa capability | tutup > 24 jam | tanpa Observer → swept, diam
    MISSED / UNREMINDED (data segar):
      INSERT outbox per Observer  dedupe "<occ>:<observer>:<status>"         → swept
    NO_REPORT, belum pernah minta sync:
      INSERT outbox sync_request ke Patient  dedupe "sync_request:<patient>:<menit tutup>"
                                                                              → sync_requested_at
    NO_REPORT, sync_requested_at ≥ 10 menit lalu:
      INSERT outbox NO_REPORT per Observer  dedupe "<occ>:<observer>:NO_REPORT" → no_report_at
    NO_REPORT, masih dalam 10 menit: tunggu

  ── Bagian 2: menunggu kabar susulan ──
  SELECT ... WHERE no_report_at IS NOT NULL AND swept_at IS NULL  FOR UPDATE SKIP LOCKED
  untuk tiap baris:
    tutup > 24 jam lalu atau notify_observer=false   → swept, diam
    masih NO_REPORT                                  → tunggu
    selain itu (TAKEN/SKIPPED/MISSED/UNREMINDED):
      INSERT outbox LATE_REPORT per Observer  dedupe "<occ>:<observer>:LATE_REPORT" → swept

  ── Bagian 3: device diam ──
  SELECT devices WHERE is_active AND last_seen_at < now - 12 jam
                   AND user_id punya family_link aktif sebagai patient
  untuk tiap device, untuk tiap Observer:
      INSERT outbox  dedupe_key = "contact_lost:<device_id>:<observer_id>:<YYYY-MM-DD UTC>"
COMMIT
```

- Status diambil dari `reported_status()`. Logika status tidak ditulis ulang di Go (P5).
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

- **Batch sync yang dipecah.** `last_sync_at` diperbarui per request. Kalau klien memecah satu
  sync menjadi beberapa request, request pertama sudah membuat data "segar" walau occurrence
  terbaru ada di request berikutnya. Klien **wajib** mengirim occurrence terbaru di batch pertama
  ([sync.md §5](sync.md#5-panduan-klien-android)).
- **Prioritas FCM.** Android boleh menurunkan prioritas data message high-priority dari app yang
  jarang menampilkan notifikasi. Akibatnya hanya keterlambatan: tanpa jawaban, keluarga menerima
  `NO_REPORT` lalu susulan, bukan tuduhan.
- **App tanpa penanganan `sync_request`.** HP tidak menjawab, jadi data basi selalu berakhir
  `NO_REPORT` setelah 10 menit. Tetap jujur, hanya lebih lambat.
- **Ditandai setelah jendela tutup.** Dosis yang dikabarkan MISSED dari data segar lalu ditandai
  TAKEN belakangan tidak mendapat kabar susulan.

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
  device = target_device_id ada ? device itu (aktif atau tidak) : device AKTIF target
  ├─ tidak ada device/token            → gagal sementara
  └─ kirim FCM
       ├─ sukses                        → sent_at = now; kalau device ber-target itu nonaktif,
       │                                  lepas fcm_token-nya (HP lama tidak menerima apa pun lagi)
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
- **TTL:** baris dengan `payload.ttl_seconds` (`sync_request` 600 detik, `device_transfer_request`
  24 jam = batas persetujuan otomatis) yang
  sudah lewat umurnya langsung `abandoned_at` tanpa dikirim. Sisa umurnya diteruskan sebagai TTL
  Android, jadi FCM juga membuangnya kalau HP tidak terjangkau.
- **Data message:** baris tanpa `title` dan `body` dikirim tanpa blok `notification` -- tidak
  tampil di HP, langsung ke `onMessageReceived`.
- "Token mati" = FCM membalas `UNREGISTERED` atau `SENDER_ID_MISMATCH`. `INVALID_ARGUMENT` tidak
  dianggap token mati.

---

## 6. Payload FCM untuk Android

Pesan tampil dan pesan senyap sama-sama dikirim sebagai **data-only payload** (tanpa blok
`notification` FCM; `title` dan `body` ditempatkan di `data.title` & `data.body`). Tujuannya
agar Android selalu memanggil `AppKitaMessagingService.onMessageReceived` saat aplikasi terbuka
maupun berada di latar belakang untuk merender floating overlay (`SYSTEM_ALERT_WINDOW`) atau
fallback notifikasi native full-custom `RemoteViews`. Semua prioritas Android `high`. Teks
`title`/`body` dirender dari `notification_templates` ([§10](#10-template-notifikasi)). Klien
membedakan jenis lewat `data.type`.

Semua pesan tampil juga membawa `data.channel` (id channel Android: `family_alert`, atau
`family_alert_urgent` untuk obat URGENT) dan notifikasi dosis/device ke Observer membawa
`data.priority` (`NORMAL`/`IMPORTANT`/`URGENT`, dari `shared_items.priority`). Pesan yang
membawa `data.occurrence_id` dipakai klien sebagai tag notifikasi, jadi kabar baru untuk dosis yang
sama (`LATE_REPORT` setelah `NO_REPORT`) menimpa kabar lama di Android, tidak menumpuk.

Semua pesan tampil membawa `data.route`: deep link tujuan saat notifikasi diketuk
(`appkita://...`, kontrak sama dengan `DeepLink` di app; lihat `docs/routing.md` di repo app).
Pengirim mengisinya lewat `notifier.Route*`; kalau lupa, `buildMessage` mengisi
`appkita://home`. App menerima rute dari `onMessageReceived` (app terbuka) maupun dari extra
intent (sistem yang menampilkan, app di latar), dan rute yang tidak dikenal dibuka di Beranda.
Data message (`sync_request`) tidak tampil, jadi tanpa rute.

| `data.type` | Field `data` lain | Penerima | Pemicu | `data.route` |
|---|---|---|---|---|
| `MISSED` | `occurrence_id`, `patient_id` | Observer | sweeper (data segar) | `appkita://keluarga/pantau/{patient_id}` |
| `UNREMINDED` | `occurrence_id`, `patient_id` | Observer | sweeper (data segar) | `appkita://keluarga/pantau/{patient_id}` |
| `NO_REPORT` | `occurrence_id`, `patient_id`, `last_sync_at` (kalau pernah sync) | Observer | sweeper (HP tidak menjawab `sync_request`) | `appkita://keluarga/pantau/{patient_id}` |
| `LATE_REPORT` | `occurrence_id`, `patient_id`, `status` (`TAKEN`/`SKIPPED`/`MISSED`/`UNREMINDED`), `acted_at` (kalau ada) | Observer | sweeper (data masuk setelah `NO_REPORT`) | `appkita://keluarga/pantau/{patient_id}` |
| `sync_request` | `reason` | Patient (**data message**, tidak tampil, TTL 10 menit) | sweeper (data basi saat jendela tutup) | — |
| `CONTACT_LOST` | `device_id`, `patient_id`, `last_seen_at` | Observer | sweeper | `appkita://keluarga/pantau/{patient_id}` |
| `link_claimed` | `link_id`, `observer_name`, `refresh`, `dialog*` | Patient | kode undangan diklaim ([family-link.md](family-link.md)) | `appkita://keluarga` |
| `link_updated` | `patient_id`, `refresh` (`family_and_observed`) | Observer (**data message**, tidak tampil, TTL 5 menit) | Patient menyetujui / mengubah level izin | — |
| `observed_sync` | `patient_id`, `refresh` (`observed_today`) | Observer (**data message**, tidak tampil, TTL 2 menit) | Patient menyinkronkan perubahan obat/dosis (`Accepted > 0`) | — |
| `observer_deleted` | `link_id`, `refresh`, `dialog*` | Patient | Observer menghapus akunnya ([auth.md](auth.md)) | `appkita://keluarga` |
| `edit_proposal` | `proposal_id`, `item_id`, `field`, `proposed_value`, `expires_at`, `observer_name`, `refresh`, `dialog*` | Patient | proposal baru ([manage.md](manage.md)) | `appkita://keluarga` |
| `edit_proposal_result` | `proposal_id`, `patient_id`, `status`, `refresh`, `dialog*` | Penanggung Jawab | proposal diterapkan/ditolak/kedaluwarsa | `appkita://keluarga/pantau/{patient_id}` |
| `device_transfer_request` | `transfer_id` | HP aktif (lama) akun itu | HP lain minta pindah ([auth.md §3.7](auth.md#37-pindah-hp)) | `appkita://pindah-hp` |
| `session_revoked` | `reason` (`moved`) | HP lama, walau sudah nonaktif | pindah HP selesai (disetujui / otomatis 24 jam) | `appkita://home` |

Field `dialog*` (diisi dari kolom `dialog_mode`, `dialog_badge`, `dialog_tone`, `dialog_icon`, `dialog_action` pada `notification_templates`, lalu ditambahkan `dialog="1"` dan `dedupe_key`): saat app berada di foreground, klien langsung merender custom dialog tengah layar dari payload ini dan menyembunyikan notifikasi status bar; di luar app tetap memakai notifikasi sistem standar.

Saran untuk klien:

- `MISSED`/`UNREMINDED`/`CONTACT_LOST` → buka layar Observer untuk `patient_id`, lalu panggil
  `GET /observed/:patient_id/today`.
- `link_claimed` → buka layar persetujuan (`GET /links/observers`).
- `edit_proposal` → `GET /proposals/pending`.
- `device_transfer_request` → buka dialog Setujui / Tolak (`GET /devices/transfer/:transfer_id`).
- `session_revoked` → hapus token, **hentikan semua alarm lokal**, tampilkan "Akunmu dipindahkan
  ke HP lain". Push ini hanya mempercepat; 401 `session_moved` tetap harus ditangani.
- `CONTACT_LOST`: format `last_seen_at` di zona Observer ("sejak kemarin 17.00").
- Tampilan `UNREMINDED` wajib berbeda dari `MISSED`: warna, ikon, dan teks (§16.1).
- `NO_REPORT` tampil netral (abu-abu, ikon awan/offline), **bukan** merah. `last_sync_at`
  diformat di zona Observer ("terakhir tersambung 06.55").
- `LATE_REPORT` menggantikan kabar `NO_REPORT` untuk `occurrence_id` yang sama (pakai tag
  notifikasi = `occurrence_id`), lalu muat ulang layar Observer.
- `sync_request` (HP Patient): **jangan tampilkan apa pun**. Jadwalkan expedited work yang langsung
  `POST /sync` -- walau tidak ada perubahan lokal, kirim batch kosong; sync kosong pun membuktikan
  datanya segar. Lihat [sync.md §5](sync.md#5-panduan-klien-android).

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
| `scheduler/sweeper_test.go` | MISSED per Observer dengan nama Patient; UNREMINDED; tanpa Observer → tanpa outbox dan tanpa `sync_request`; idempoten; ditimbang sekali (`swept_at`, bahkan setelah outbox dihapus); SNOOZED dikabarkan; `notify_observer=false`, tanpa capability, dan dosis > 24 jam ditimbang tanpa dikabarkan; data basi → `sync_request` dulu, tanpa kabar ke keluarga; HP menjawab → MISSED; HP menjawab TAKEN → tanpa kabar; tanpa jawaban → `NO_REPORT` lalu `LATE_REPORT` (TAKEN dan MISSED); satu `sync_request` per menit tutup; susulan > 24 jam ditutup diam-diam; CONTACT_LOST |
| `scheduler/outbox_worker_test.go` | sukses, token mati, error sementara → backoff, tanpa device → backoff, percobaan ke-12 → abandoned; lewat TTL → abandoned tanpa dikirim; `sync_request` dikirim sebagai data message dengan sisa TTL; `target_device_id` sampai ke HP nonaktif lalu tokennya dilepas, HP aktif tetap memegang token |
| `notifier/fcm_test.go` | data message tanpa blok `notification`, prioritas high, TTL Android; pesan tampil tanpa TTL |
| `repository/occurrence_status_test.go` | `reported_status()` per cabang: segar/basi/belum pernah sync, TAKEN/SKIPPED/PENDING tidak tersentuh |
| `repository/outbox_repository_test.go` | enqueue idempoten (`inserted=false` untuk duplikat), lease klaim, baris abandoned tidak diklaim lagi |
| `repository/occurrence_repository_test.go` | `ClaimOverdue`: NONE + SNOOZED masuk, TAKEN / belum jatuh tempo / sudah di-sweep / sudah `NO_REPORT` / di luar horizon tidak; status dan `can_report` dari SQL; `ClaimAwaitingReport` |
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
| Tidak menuduh dari data basi (P2) | ✅ `reported_status()`, `sync_request`, `NO_REPORT`, `LATE_REPORT` |
| Kabar pertama < 15 menit (§17) | ✅ ≈ 12 menit paling lambat (`NO_REPORT`); MISSED yang pasti bisa menyusul |
| Outbox dalam transaksi yang sama, worker terpisah, retry + backoff (§14.10) | ✅ plus lease dan batas percobaan |
| `dedupe_key = occurrence + observer + jenis` (§14.10) | ✅ |
| Token mati → hapus `devices.fcm_token` (§14.10) | ✅ |
| `fcm_token` unik (§5.2) | ✅ |
| Satu perangkat aktif per Patient (§12.4) | ✅ |
| Kolom cadangan eskalasi (§22) | ✅ |

---

## 10. Template notifikasi

Teks notifikasi tidak ditulis di kode. Semua judul, isi, dan metadata dialog foreground diambil dari tabel
`notification_templates` ([00021](../migrations/00021_create_notification_templates.sql),
[00024](../migrations/00024_create_device_transfers.sql),
[00029](../migrations/00029_add_template_dialog_metadata.sql)), jadi
mengubah kata-kata atau menambah varian cukup lewat SQL, tanpa deploy.

```
notification_templates  key, locale ('id'), channel (push|local), audience (patient|observer),
                        title, body, description, dialog_mode, dialog_badge, dialog_tone,
                        dialog_icon, dialog_action, updated_at          PK (key, locale)
```

- **`push`**: dirender server ([internal/notifier/templates.go](../internal/notifier/templates.go))
  saat baris outbox ditulis; payload outbox menyimpan **teks jadi**.
- **`local`**: dirender app di HP Patient (pengingat dosis, stok). Server tidak mengisinya, hanya
  membagikannya lewat `GET /api/v1/notification-templates?channel=local`.
- **Cache**: server memuat semua template push sekali, lalu memuat ulang paling cepat tiap 60 detik.
  Perubahan SQL berlaku paling lama 1 menit kemudian. DB gagal dibaca → cache lama tetap dipakai.
- **Fallback**: setiap kunci punya salinan di
  [template_fallback.go](../internal/notifier/template_fallback.go). Dipakai kalau barisnya hilang
  dari DB (dicatat sebagai warning), sehingga notifikasi tidak pernah terkirim kosong. Test
  memastikan fallback sama persis dengan seed migrasi.

### 10.1 Placeholder

`{{nama}}` diganti nilai variabel. Variabel yang tidak dikenal atau kosong menjadi string kosong,
spasi ganda dan spasi sebelum tanda baca dirapikan, lalu huruf pertama judul/isi dikapitalkan
("keluarga kamu belum ..." → "Keluarga kamu belum ...").

| Variabel | Isi | Dipakai di |
|---|---|---|
| `patient_name` | `users.display_name` Patient, kosong → "keluarga kamu" | dosis, device |
| `item_label` | `shared_items.public_label`, kosong → "obat" | dosis |
| `local_label` | jam dinding Patient, "07:00" | dosis |
| `observer_name` | `display_name` Observer | `link.claimed`, `link.observer_deleted` |
| `to_device_name` | `devices.device_name` HP tujuan, kosong → "HP lain" | `device.transfer_request`, `session.moved` |
| `medicine_name`, `details`, `time`, `stock`, `days` | diisi app | channel `local` |

### 10.2 Daftar kunci

| Kunci | Channel | Audience | Kapan |
|---|---|---|---|
| `dose.missed` / `dose.missed.urgent` | push | observer | `MISSED` |
| `dose.unreminded` / `dose.unreminded.urgent` | push | observer | `UNREMINDED` |
| `dose.no_report` | push | observer | `NO_REPORT` |
| `dose.late_report.taken` / `.skipped` / `.missed` / `.unreminded` | push | observer | `LATE_REPORT` per status |
| `device.contact_lost` | push | observer | `CONTACT_LOST` |
| `proposal.applied` / `.rejected` / `.expired` | push | observer | `edit_proposal_result` |
| `link.claimed` | push | patient | `link_claimed` |
| `link.observer_deleted` | push | patient | `observer_deleted` |
| `proposal.created` | push | patient | `edit_proposal` |
| `device.transfer_request` | push | patient | `device_transfer_request` (ke HP lama) |
| `session.moved` | push | patient | `session_revoked` (ke HP lama setelah pindah) |
| `reminder.dose` / `.important` / `.urgent` | local | patient | pengingat dosis per prioritas |
| `reminder.renotify` | local | patient | pengingat ulang selama belum ditandai |
| `reminder.public` | local | patient | versi layar kunci, **tanpa nama obat** |
| `stock.low` / `stock.empty` | local | patient | stok hampir habis / habis |

Judul notifikasi dosis untuk Observer selalu diawali nama Patient, karena satu Observer bisa
memantau lebih dari satu orang. Semantik §1.1 tetap: MISSED = "belum menandai", bukan "belum
minum"; UNREMINDED = masalah aplikasi/izin, bukan kelalaian Patient.

### 10.3 Prioritas dan varian urgent

`shared_items.priority` (`NORMAL` | `IMPORTANT` | `URGENT`, [00022](../migrations/00022_add_shared_item_priority.sql))
dikirim app lewat `POST /sync` ([sync.md](sync.md)). Untuk obat `URGENT`, sweeper memakai kunci
`<key>.urgent` kalau barisnya ada, selain itu kunci dasar; channel Android `family_alert_urgent`.
`IMPORTANT` memakai teks dasar dan `family_alert` (bedanya ada di pengingat lokal di HP Patient).

### 10.4 Mengubah atau menambah template

```sql
-- Ubah kata-kata (berlaku paling lama 60 detik kemudian, tanpa restart):
UPDATE notification_templates
SET title = '{{patient_name}} belum menandai obat jam {{local_label}}', updated_at = now()
WHERE key = 'dose.missed' AND locale = 'id';

-- Tambah varian urgent untuk kunci yang belum punya:
INSERT INTO notification_templates (key, channel, audience, title, body, description)
VALUES ('dose.no_report.urgent', 'push', 'observer',
        'Penting: {{patient_name}} belum ada kabar obat {{local_label}}',
        'HP {{patient_name}} belum mengirim kabar untuk {{item_label}} jam {{local_label}}.',
        'NO_REPORT untuk obat URGENT');
```

Kunci baru yang dipakai **kode** juga wajib ditambahkan ke `template_fallback.go` dan migrasi
(test akan gagal kalau tidak). Varian `.urgent` untuk kunci yang sudah ada cukup lewat SQL.

### 10.5 Endpoint

```http
GET /api/v1/notification-templates?channel=local
Authorization: Bearer <access_token>
X-Device-ID: <uuid>
```

```json
{
  "status": "success",
  "data": [
    { "key": "reminder.dose", "title": "Waktunya minum {{medicine_name}}", "body": "{{details}}",
      "updated_at": "2026-10-29T05:04:14Z" }
  ]
}
```

- `channel` wajib, `push` atau `local` (selain itu `400 validation_error`). Locale tetap `id`.
- Cukup JWT (tidak butuh sesi aktif): isinya bukan data pengguna.
- App menyimpan hasilnya dan merender sendiri; kalau belum pernah berhasil mengambil, app memakai
  teks bawaannya.
