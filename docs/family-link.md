# Family Link: Menghubungkan Keluarga dan Layar Observer

Dokumen ini menjelaskan bagaimana satu akun mulai memantau akun lain, bagaimana aksesnya diatur
dan dicabut, dan apa yang bisa dibaca Observer. Acuan PRD: §9.4, §12.1, §12.2, §12.3, §12.6,
§12.7, §14.7, §14.8.

**Ringkasan:**

- Peran bersifat **kontekstual per relasi**. Satu akun bisa menjadi Patient untuk dirinya sendiri
  dan Observer untuk ibunya sekaligus.
- Alur: Patient membuat **kode undangan** → Observer **mengklaim** (Patient diberi tahu) →
  Patient **menyetujui**. Tidak ada auto-approve.
- Kode 8 karakter, disimpan sebagai **SHA-256**, berlaku **15 menit**, sekali pakai. Klaim dibatasi
  5/menit per IP dan 20/jam per akun.
- **Revoke berlaku seketika** karena setiap bacaan Observer mengecek `family_links` di DB. Observer
  tidak diberi tahu bahwa aksesnya dicabut.
- Observer melihat dosis menurut **tanggal lokal Patient**, sesuai level izinnya, plus keterangan
  kontak HP supaya layar kosong selalu bisa dijelaskan.
- Setiap invite, claim, approve, reject, revoke, dan perubahan level dicatat di `permission_audit`.

---

## Daftar isi

1. [Konsep](#1-konsep)
2. [Skema database](#2-skema-database)
3. [Implementasi](#3-implementasi)
4. [Kontrak API](#4-kontrak-api)
5. [Panduan klien Android](#5-panduan-klien-android)
6. [Pengujian](#6-pengujian)
7. [Kesesuaian dengan PRD v2](#7-kesesuaian-dengan-prd-v2)

---

## 1. Konsep

### 1.1 Siklus hidup relasi

```
                 claim (Observer)          approve (Patient)
   [pending] ───────────────────► [claimed] ─────────────────► [active] ──┐
       │                              │                           │       │ level (Patient)
       │ claim setelah 15 menit       │ reject / revoke           │       │ VIEW_BASIC ⇄ VIEW_FULL ⇄ MANAGE_LIMITED
       ▼                              ▼                           │       │
   [expired]                      [revoked] ◄──── revoke ─────────┘ ◄─────┘
```

- `pending` hanya punya `patient_id` dan hash kode. `observer_id` masih `NULL`.
- Kode **terbakar** saat diklaim (`invite_code_hash = NULL`), jadi tidak bisa diklaim dua kali.
- Klaim oleh Observer yang sudah memantau Patient itu ditolak **tanpa** membakar kodenya.
- `revoked` adalah status akhir. Pasangan yang sama boleh membuat relasi baru nanti.
- Hapus akun (oleh Patient maupun Observer) mencabut semua relasinya ([auth.md](auth.md)).

### 1.2 Kenapa tidak ada auto-approve

Kode bisa dikirim lewat WhatsApp lalu diteruskan ke orang lain. Pertahanannya dua: masa berlaku
pendek dan persetujuan eksplisit Patient (§12.2). Supaya Patient tidak perlu terus membuka app
untuk menunggu, server mengirim push `link_claimed` begitu kodenya diklaim.

### 1.3 Kenapa revoke harus seketika

JWT tidak bisa ditarik kembali, tapi itu tidak relevan di sini. Revoke Observer adalah urusan
**otorisasi**, bukan sesi. Setiap endpoint `/observed/...` mencari baris `family_links` berstatus
`active` di setiap request. Setelah revoke, panggilan berikutnya langsung `403`, walaupun access
token Observer masih berlaku 14 menit lagi.

### 1.4 Level izin (§12.3)

| Level | Status harian | Riwayat | Label obat | Ajukan perubahan |
|---|---|---|---|---|
| `VIEW_BASIC` (default) | ✅ jam + status | ringkasan 7 hari (hitungan per hari) | ❌ | ❌ |
| `VIEW_FULL` | ✅ + `item_id` | 90 hari, dengan rincian dosis | ✅ kalau `public_label` diisi | ❌ |
| `MANAGE_LIMITED` | ✅ + `item_id` | 90 hari, dengan rincian dosis | ✅ | ✅ lewat proposal + PIN ([manage.md](manage.md)) |

Kode undangan selalu memberi `VIEW_BASIC`. Patient mengubah level lewat `POST /links/level`:

- Naik ke `MANAGE_LIMITED` mensyaratkan PIN Penanggung Jawab sudah diaktifkan.
- Turun **dari** `MANAGE_LIMITED` membatalkan semua proposal pending relasi itu dalam transaksi
  yang sama, jadi hak edit tercabut seketika (§12.6).

### 1.5 "Hari ini" menurut Patient

Server murni UTC dan tidak menyimpan zona waktu (§6.2). Tanggal lokal Patient diturunkan dari
datanya sendiri: occurrence terakhir yang sudah jatuh tempo memberi
`selisih = (local_date + local_label) − due_at`, dibulatkan ke 15 menit. "Hari ini" adalah
`now + selisih`. Kalau Patient pindah zona dan jadwal barunya naik, selisihnya ikut berubah.

Klien boleh mengirim `?date=YYYY-MM-DD` untuk tanggal tertentu. Patient yang belum punya
occurrence sama sekali memakai tanggal UTC (`date_source: "utc_fallback"`).

### 1.6 Tiga bentuk diam di layar Observer (§9.4, P3)

Daftar dosis yang kosong bisa berarti tiga hal yang sangat berbeda. Respons Observer membawa blok
`contact` supaya klien bisa memilih kalimat yang jujur:

| `contact.state` | Artinya | Contoh kalimat |
|---|---|---|
| `OK` | HP aktif mengirim kabar dalam 12 jam terakhir | (tampilkan dosis) / "Tidak ada jadwal obat hari ini" |
| `CONTACT_LOST` | HP aktif diam > 12 jam | "HP Ibu belum terhubung sejak kemarin 17.00" |
| `NO_ACTIVE_DEVICE` | Tidak ada HP aktif (logout) | "Ibu belum masuk di HP mana pun" |
| `NEVER_SYNCED` | Patient belum pernah sync | "Ibu belum menghubungkan jadwalnya" |

`schedule_covers_date: false` berarti jadwal tanggal itu belum naik ke server (di luar
`horizon_until`). Daftar kosong dalam keadaan itu berarti "belum tahu", bukan "tidak ada jadwal".

---

## 2. Skema database

Migrasi: [00009](../migrations/00009_create_family_links.sql),
[00012](../migrations/00012_add_link_last_viewed.sql),
[00016](../migrations/00016_add_audit_proposal_id.sql).

```
family_links      id, patient_id → users, observer_id → users (NULL sampai diklaim),
                  invite_code_hash, permission_level, status, expires_at,
                  created_at, activated_at, revoked_at, last_viewed_at
permission_audit  id, link_id (tanpa FK), actor_id, action, from_level, to_level,
                  proposal_id, at
```

| Objek | Kenapa |
|---|---|
| `invite_code_hash` (SHA-256) | DB bocor tidak membocorkan kode yang masih berlaku |
| `idx_link_active` UNIQUE `(patient_id, observer_id) WHERE status='active'` | Satu relasi aktif per pasangan, dijamin DB |
| `last_viewed_at` | "Kapan terakhir dia membuka data kamu" (§12.6). Diisi tiap bacaan Observer, paling sering 1×/menit |
| `permission_audit.link_id` tanpa FK | Jejak audit bertahan walau link-nya dihapus |

Nilai `permission_audit.action`: `invite`, `claim`, `approve`, `reject`, `revoke`,
`change_level`, `proposal_applied`, `proposal_rejected`, `proposal_expired`.

---

## 3. Implementasi

| File | Tanggung jawab |
|---|---|
| [internal/handler/family_link_handler.go](../internal/handler/family_link_handler.go) | HTTP linking + Observer, pemetaan error |
| [internal/service/family_link_service.go](../internal/service/family_link_service.go) | Kode, normalisasi, transisi status, level, audit, notifikasi klaim |
| [internal/service/observed_service.go](../internal/service/observed_service.go) | Daftar, today, history, tanggal lokal, keadaan kontak |
| [internal/repository/family_link_repository.go](../internal/repository/family_link_repository.go) | Query, `FOR UPDATE` saat klaim, batalkan proposal, `last_viewed_at` |
| [internal/repository/user_repository.go](../internal/repository/user_repository.go) | Nama tampilan, status PIN |
| [internal/model/family_link.go](../internal/model/family_link.go) | Model, konstanta, DTO |

**Kode:** 8 karakter dari `23456789ABCDEFGHJKMNPQRSTUVWXYZ` (tanpa 0/O, 1/I/L), `crypto/rand`
dengan rejection sampling. Saat klaim, kode diubah ke huruf besar dan spasi/tanda hubung dibuang.

**Transaksi:** setiap aksi membaca link → cek pemilik → cek status → ubah → tulis audit dalam satu
transaksi. Klaim memakai `FOR UPDATE`, jadi dua klaim bersamaan antre dan yang kedua mendapat
`invite_invalid`. Penolakan yang harus tetap menyimpan sesuatu (kode kedaluwarsa jadi `expired`)
memakai pola `denied`: transaksi commit, error dikembalikan sesudahnya.

---

## 4. Kontrak API

Semua endpoint butuh `Authorization: Bearer` dan `X-Device-ID`. Endpoint `/links/*` juga butuh
**sesi aktif**. Endpoint `/observed*` cukup JWT, karena otorisasinya dicek ke DB di setiap request.

| Method | Path | Dipanggil oleh | Body |
|---|---|---|---|
| POST | `/api/v1/links/invite` | Patient | – |
| POST | `/api/v1/links/claim` | Observer | `{ "code": "K7M2Q9XA" }` |
| POST | `/api/v1/links/approve` | Patient | `{ "link_id": "..." }` |
| POST | `/api/v1/links/reject` | Patient | `{ "link_id": "..." }` |
| POST | `/api/v1/links/revoke` | Patient | `{ "link_id": "..." }` |
| POST | `/api/v1/links/level` | Patient | `{ "link_id": "...", "level": "VIEW_FULL" }` |
| POST | `/api/v1/links/upgrade` | Patient | `{ "link_id": "..." }` = level `MANAGE_LIMITED` |
| GET | `/api/v1/links/observers` | Patient | – |
| GET | `/api/v1/observed` | Observer | – |
| GET | `/api/v1/observed/:patient_id/today` | Observer | `?date=YYYY-MM-DD` opsional |
| GET | `/api/v1/observed/:patient_id/history` | Observer | `?days=N` opsional |

### 4.1 Invite → `201`

```json
{ "status": "success", "data": { "link_id": "5b0c...", "code": "K7M2Q9XA", "expires_at": "2026-10-14T07:15:00Z" } }
```

### 4.2 Claim → `200`

```json
{
  "status": "success",
  "message": "Kode diterima, menunggu persetujuan pemilik akun",
  "data": { "link_id": "5b0c...", "status": "claimed", "patient_id": "01a0e77c-...", "patient_name": "Ibu" }
}
```

Patient menerima push `link_claimed`: "Budi ingin memantau kamu. Buka aplikasi untuk menyetujui
atau menolak."

### 4.3 Approve / reject / revoke / level → `200`

```json
{ "status": "success", "message": "Relasi disetujui" }
```

| Aksi | Status awal yang diizinkan | Hasil |
|---|---|---|
| approve | `claimed` | `active`, `activated_at = now` |
| reject | `claimed` | `revoked`, proposal pending batal |
| revoke | `active` atau `claimed` | `revoked`, `revoked_at = now`, proposal pending batal |
| level | `active` | level baru; turun dari `MANAGE_LIMITED` membatalkan proposal pending |

### 4.4 Daftar Observer ("Siapa yang memantau saya")

```json
{
  "status": "success",
  "data": [
    {
      "link_id": "5b0c...",
      "observer_id": "01b1f88d-...",
      "observer_name": "Budi",
      "permission_level": "VIEW_BASIC",
      "status": "active",
      "created_at": "2026-10-14T07:00:00Z",
      "activated_at": "2026-10-14T07:03:00Z",
      "last_viewed_at": "2026-10-14T09:41:00Z"
    }
  ]
}
```

Urut terbaru dulu, semua status (termasuk `pending` dengan `observer_id: ""`, `revoked`,
`expired`). Klien yang memfilter.

### 4.5 Status harian Patient (Observer)

```http
GET /api/v1/observed
```

```json
{ "status": "success", "data": [ { "link_id": "5b0c...", "patient_id": "01a0e77c-...", "patient_name": "Ibu",
  "permission_level": "VIEW_FULL", "status": "active", "activated_at": "2026-10-14T07:03:00Z" } ] }
```

Hanya relasi `claimed` (menunggu persetujuan) dan `active`. Relasi yang dicabut atau ditolak
hilang tanpa keterangan.

```http
GET /api/v1/observed/01a0e77c-.../today
```

```json
{
  "status": "success",
  "data": {
    "patient_id": "01a0e77c-...",
    "permission_level": "VIEW_FULL",
    "date": "2026-10-14",
    "date_source": "inferred",
    "items": [
      { "occurrence_id": "0191...", "due_at": "2026-10-14T00:00:00Z", "local_label": "07:00",
        "status": "TAKEN", "item_id": "0191...", "public_label": "Obat tensi" },
      { "occurrence_id": "0191...", "due_at": "2026-10-14T12:00:00Z", "local_label": "19:00",
        "status": "PENDING", "item_id": "0191...", "public_label": "Obat tensi" }
    ],
    "contact": {
      "state": "OK",
      "last_seen_at": "2026-10-14T06:58:00Z",
      "last_sync_at": "2026-10-14T06:58:00Z",
      "horizon_until": "2026-10-28T00:00:00Z",
      "schedule_covers_date": true
    }
  }
}
```

- `status`: `PENDING`, `TAKEN`, `SKIPPED`, `MISSED`, `UNREMINDED`, atau `NO_REPORT`, dari
  `reported_status()`. `NO_REPORT` = jendela sudah tutup tapi HP Patient belum sync sejak itu, jadi
  server **belum tahu**; begitu HP sync, status berubah ke status sebenarnya
  ([notification.md §1.3](notification.md#13-data-segar-minta-sync-kabar-susulan-p2)).
- `item_id` dan `public_label` tidak ada untuk `VIEW_BASIC`.
- Dosis dengan `notify_observer: false` tidak ditampilkan.
- `date_source`: `query`, `inferred`, atau `utc_fallback` (lihat §1.5).

### 4.6 Riwayat

```http
GET /api/v1/observed/01a0e77c-.../history?days=30
```

```json
{
  "status": "success",
  "data": {
    "patient_id": "01a0e77c-...",
    "permission_level": "VIEW_FULL",
    "from": "2026-09-15",
    "to": "2026-10-14",
    "totals": { "taken": 52, "skipped": 1, "missed": 3, "unreminded": 2, "no_report": 0, "pending": 1 },
    "adherence": 0.9286,
    "days": [
      { "date": "2026-09-15", "counts": { "taken": 2, "skipped": 0, "missed": 0, "unreminded": 1, "no_report": 0, "pending": 0 },
        "adherence": 1, "items": [ ... ] }
    ],
    "contact": { ... }
  }
}
```

- Rentang berakhir di "hari ini" menurut Patient. `days` maksimal 7 untuk `VIEW_BASIC` dan 90
  untuk level di atasnya; nilai lebih besar dipotong.
- Satu entri per hari, termasuk hari tanpa dosis.
- `adherence = TAKEN / (TAKEN + SKIPPED + MISSED)`, rumus yang dikunci §8.5. `UNREMINDED` dan
  `NO_REPORT` keluar dari penyebut dan dilaporkan terpisah. `null` kalau penyebutnya nol.
- `items` per hari hanya untuk `VIEW_FULL` ke atas.

### 4.7 Kode error

| HTTP | `code` | Arti |
|---|---|---|
| 400 | `invalid_body` | body bukan JSON valid |
| 400 | `validation_error` | `link_id`/`patient_id` bukan UUID, level tidak dikenal, `date` salah format |
| 400 | `invite_invalid` | kode salah, sudah dipakai, atau kedaluwarsa |
| 400 | `self_link` | Patient mengklaim kodenya sendiri |
| 403 | `forbidden` | bukan pemilik link, **atau** tidak ada relasi aktif ke patient itu |
| 404 | `link_not_found` | `link_id` tidak ada |
| 409 | `link_conflict` | status link tidak cocok, atau pasangan ini sudah punya relasi aktif |
| 409 | `pin_not_set` | naik ke `MANAGE_LIMITED` sebelum PIN diaktifkan |
| 429 | `rate_limited` | klaim terlalu sering (header `Retry-After`) |

---

## 5. Panduan klien Android

**Sisi Patient**

1. "Undang keluarga" → `POST /links/invite` → tampilkan kode + QR + hitung mundur dari
   `expires_at`.
2. Push `link_claimed` → layar persetujuan. Layar ini wajib menjelaskan **persis** apa yang akan
   dilihat Observer sebelum tombol Setujui (§12.6, §14.7).
3. "Siapa yang memantau saya" = `GET /links/observers` difilter `active`: nama, sejak kapan
   (`activated_at`), level, dan "terakhir membuka data kamu" (`last_viewed_at`). Tombol cabut =
   `POST /links/revoke`.
4. Ubah level dari halaman yang sama (`POST /links/level`). Sebelum "Jadikan Penanggung Jawab",
   pastikan PIN sudah diaktifkan ([manage.md](manage.md)).

**Sisi Observer**

1. Input kode / scan QR → `POST /links/claim` → tampilkan "Menunggu persetujuan Ibu" memakai
   `patient_name`.
2. Beranda Observer = `GET /observed`, lalu `GET /observed/:patient_id/today` per orang.
3. `403 forbidden` pada endpoint Observer berarti relasinya sudah tidak aktif. Hapus orang itu dari
   daftar diam-diam, tanpa pesan "kamu dicabut" (§12.6).
4. Layar wajib menampilkan catatan permanen "Ditandai sendiri oleh Ibu di aplikasi" dan tidak
   pernah kosong tanpa kalimat: pakai `contact.state` dan `schedule_covers_date` (§1.6).
5. Tampilan `UNREMINDED` harus berbeda dari `MISSED`, dan tidak berbentuk tuduhan (§16.1).
6. `NO_REPORT` tampil netral ("Belum ada kabar"), bukan merah, dengan `contact.last_sync_at` sebagai
   keterangan ("terakhir tersambung 06.55").

---

## 6. Pengujian

| Test | Membuktikan |
|---|---|
| `service/family_link_service_test.go` | invite → claim → approve; kode sekali pakai; kode kedaluwarsa; tidak bisa memantau diri sendiri; revoke seketika; approve hanya pemilik; kode diketik huruf kecil + spasi diterima dan Patient diberi tahu; Observer yang sudah memantau ditolak tanpa membakar kode; level: validasi, PIN wajib untuk `MANAGE_LIMITED`, turun level membatalkan proposal, audit `change_level` |
| `service/manage_service_db_test.go` | (Postgres) kode kedaluwarsa tersimpan `expired`; revoke dan turun level membatalkan proposal pending |
| `service/observed_service_db_test.go` | (Postgres) tanggal lokal Patient dengan selisih jam yang selalu beda tanggal dari UTC; `?date=`; `notify_observer=false` disembunyikan; level Basic vs Full; keadaan kontak; tanpa relasi / setelah revoke → forbidden; `last_viewed_at`; daftar yang dipantau; riwayat + adherence + batas hari per level |
| `repository/family_link_repository_test.go` | `FindActiveLink` hanya `active`; pencarian kode hanya `pending` |
| `routes/routes_test.go` | endpoint Observer tanpa token → 401 |

---

## 7. Kesesuaian dengan PRD v2

| Aturan PRD | Status |
|---|---|
| Peran kontekstual per relasi (§12.1) | ✅ |
| Kode 8 karakter tanpa karakter ambigu, SHA-256, 15 menit, sekali pakai (§12.2) | ✅ |
| Rate limit klaim 5/menit/IP, 20/jam/akun (§12.2) | ✅ |
| Tidak ada auto-approve (§12.2) | ✅ |
| Patient diberi tahu saat kode diklaim (§14.7) | ✅ |
| Satu relasi aktif per pasangan (§5.2) | ✅ dibalas 409 |
| Level `VIEW_BASIC` / `VIEW_FULL` / `MANAGE_LIMITED` dibedakan (§12.3) | ✅ |
| Naik ke Penanggung Jawab butuh PIN aktif (§12.2) | ✅ |
| Turun level / revoke membatalkan proposal pending, transaksi sama (§12.6) | ✅ |
| Revoke seketika lewat otorisasi per request, senyap ke Observer (§12.6) | ✅ |
| Daftar Observer: siapa, sejak kapan, level, terakhir membuka data (§12.6) | ✅ |
| Audit semua perubahan (§12.6) | ✅ |
| Observer: daftar orang yang dipantau (§12.7) | ✅ status ringkas "2/3 hari ini" belum ada di daftar |
| Layar Observer tidak pernah kosong tanpa penjelasan (§9.4, §12.7) | ✅ blok `contact` |
| "Hari ini" menurut Patient | ✅ |
| Observer menghapus akun → link revoked, Patient diberi tahu (§12.6) | ✅ |
| Adherence mengecualikan obat terarsip (§8.5) | ❌ belum |
