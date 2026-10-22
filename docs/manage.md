# Penanggung Jawab: PIN dan Proposal Perubahan

Dokumen ini menjelaskan bagaimana Penanggung Jawab (`MANAGE_LIMITED`) mengusulkan perubahan
jadwal, dosis, atau stok tanpa memindahkan sumber kebenaran dari HP Patient. Acuan PRD: §3 (P-D),
§5.2, §6.4, §12.2, §12.3, §12.6, §14.11.

**Ringkasan:**

- Penanggung Jawab **mengajukan**, bukan menulis. Server hanya menyimpan niat di
  `edit_proposals` (kotak surat), lalu memberi tahu HP Patient lewat FCM.
- Setiap pengajuan digerbangi **PIN step-up** yang diaktifkan Patient sendiri dan diberikan ke
  Penanggung Jawab di luar aplikasi. Rate limit: 5 PIN salah / 15 menit, dicek **sebelum** bcrypt.
- **Patient tetap harus konfirmasi di HP-nya.** PIN membuktikan siapa yang mengajukan, bukan izin
  untuk melewati Patient.
- Hanya tiga field (`SCHEDULE_TIMES`, `DOSAGE_NOTE`, `STOCK_COUNT`), dengan bentuk dan rentang
  nilai yang divalidasi server. Proposal kedaluwarsa dalam **48 jam** dan menjadi `expired`.
- Setiap keputusan (diterapkan, ditolak, kedaluwarsa) masuk `permission_audit` dan dikabarkan ke
  Penanggung Jawab.
- Server **tidak pernah** menerapkan `proposed_value`. HP Patient yang menerapkannya ke Room, lalu
  sync seperti perubahan biasa.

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

### 1.1 Kenapa proposal, bukan tulisan langsung

Kalau Observer bisa menulis langsung ke server, server ikut memegang kebenaran jadwal, dan HP
Patient harus menariknya balik lalu merekonsiliasi. Itu membuka lagi semua masalah yang sengaja
ditutup oleh sync push-only (§12.4). Bentuk itu adalah "Co-Manage" yang ditolak permanen (§22).

Manage Limited berbeda: objek yang berubah di server hanya `edit_proposals`. Yang mengubah
kebenaran tetap HP Patient, lewat jalur yang sama dengan tap "Simpan" di form obat.

### 1.2 Alur lengkap (§14.11)

```
PENANGGUNG JAWAB                     SERVER                               HP PATIENT
  │                                    │                                      │
  ├─ POST /proposals + PIN ───────────►│                                      │
  │                                    ├─ link aktif & MANAGE_LIMITED?        │
  │                                    ├─ id sudah ada? → kembalikan yang ada │
  │                                    ├─ kunci baris user Patient            │
  │                                    ├─ PIN aktif? tidak → 409              │
  │                                    ├─ gagal ≥ 5 dalam 15 menit? → 429     │
  │                                    ├─ bcrypt.Compare  salah → 401         │
  │                                    │    (percobaan TETAP tersimpan)       │
  │                                    ├─ INSERT edit_proposals (pending)     │
  │                                    ├─ INSERT outbox → Patient             │
  │◄──────────── 202 {proposal_id} ────┤                                      │
  │                                    ├──── FCM type=edit_proposal ─────────►│
  │                                    │◄──── GET /proposals/pending ─────────┤
  │                                    │                     layar sebelum/sesudah
  │                                    │                     Terima: ubah Room LOKAL,
  │                                    │                     materialisasi ulang occurrence
  │                                    │                     MASA DEPAN saja
  │                                    │◄──── PATCH /proposals/:id ───────────┤
  │                                    ├─ status + permission_audit           │
  │◄── FCM type=edit_proposal_result ──┤                                      │
  │                                    │◄──── POST /sync (perubahan biasa) ───┤
```

Proposal yang tidak diputuskan dalam 48 jam diubah menjadi `expired` oleh Janitor (setiap 5
menit), diaudit, dan pengusulnya dikabari.

### 1.3 Batas yang wajib dijaga (§6.4)

| Batas | Ditegakkan di |
|---|---|
| Hanya `SCHEDULE_TIMES`, `DOSAGE_NOTE`, `STOCK_COUNT` | service + `CHECK` di DB |
| `proposed_value` divalidasi dua kali | server (bentuk + rentang, §4.3) **dan** klien Patient saat menerapkan |
| Patient wajib konfirmasi, tidak ada auto-apply | hanya Patient pemilik yang bisa `PATCH` |
| Kedaluwarsa 48 jam → `expired`, bukan `applied` | `ProposalTTL`, dicek saat resolve + Janitor |
| Occurrence yang sudah lewat tidak pernah berubah | **klien** Patient saat menerapkan |
| Revoke / turun level membatalkan proposal pending | transaksi yang sama ([family-link.md](family-link.md)) |

### 1.4 PIN

- Satu PIN per Patient, berlaku untuk semua Penanggung Jawab-nya.
- **Tidak** dibuat saat register. `users.manage_pin_hash = NULL` berarti fitur ini nonaktif, dan
  relasi tidak bisa dinaikkan ke `MANAGE_LIMITED`.
- Disimpan sebagai bcrypt, 4–12 karakter.
- Rate limit terpisah dari throttle login: 5 percobaan gagal dalam 15 menit per
  `(patient, actor)`, dicek sebelum `bcrypt.Compare`. Percobaan yang gagal disimpan walau
  pengajuannya ditolak (pola `denied`), dan baris user Patient dikunci selama pengecekan, jadi
  tebakan paralel tidak bisa menyelinap.
- Diberikan ke Penanggung Jawab secara lisan atau tulisan tangan, **bukan** lewat kanal yang sama
  dengan kode undangan (§12.2).

---

## 2. Skema database

Migrasi: [00011](../migrations/00011_create_edit_proposals.sql),
[00016](../migrations/00016_add_audit_proposal_id.sql).

```
users             + manage_pin_hash, manage_pin_set_at
pin_attempts      id, patient_id → users, actor_id → users, succeeded, attempted_at
edit_proposals    id (dari klien), patient_id → users, link_id → family_links (CASCADE),
                  proposed_by → users, item_id (opak), field, proposed_value jsonb,
                  status, created_at, expires_at, resolved_at
permission_audit  + proposal_id
```

| Objek | Kenapa |
|---|---|
| `idx_pin_attempts_sweep (patient_id, actor_id, attempted_at)` | Hitung gagal 15 menit terakhir tanpa scan |
| `pin_attempts` menyimpan yang sukses juga | Audit: proposal mana yang lolos PIN dan kapan |
| `CHECK field IN (...)`, `CHECK status IN (...)` | Batas ditegakkan juga oleh DB |
| `idx_proposal_pending (patient_id) WHERE status='pending'` | Daftar pending milik Patient |
| `permission_audit.proposal_id` | "Siapa yang ubah dosis Ibu" terjawab dari database (§12.6) |

---

## 3. Implementasi

| File | Tanggung jawab |
|---|---|
| [internal/handler/manage_handler.go](../internal/handler/manage_handler.go) | HTTP: PIN, upgrade, proposal, pemetaan error |
| [internal/service/manage_service.go](../internal/service/manage_service.go) | Validasi, idempotensi, rate limit PIN, bcrypt, proposal + outbox, resolve, kedaluwarsa, audit |
| [internal/service/family_link_service.go](../internal/service/family_link_service.go) | `SetLevel` / `UpgradeToManage` |
| [internal/repository/manage_repository.go](../internal/repository/manage_repository.go) | PIN (dengan kunci baris), percobaan, proposal, `ExpireOverdue ... RETURNING`, audit, outbox |
| [internal/scheduler/janitor.go](../internal/scheduler/janitor.go) | Menjalankan `ExpireOverdue` setiap 5 menit |
| [internal/model/edit_proposal.go](../internal/model/edit_proposal.go) | Model, konstanta, `ProposalTTL`, DTO |

---

## 4. Kontrak API

Semua endpoint butuh `Authorization: Bearer`, `X-Device-ID`, dan **sesi aktif**.

| Method | Path | Dipanggil oleh | Sukses |
|---|---|---|---|
| POST | `/api/v1/manage-pin` | Patient | `200` |
| POST | `/api/v1/links/level` atau `/api/v1/links/upgrade` | Patient | `200` |
| POST | `/api/v1/proposals` | Penanggung Jawab | `202` |
| GET | `/api/v1/proposals/pending` | Patient | `200` |
| PATCH | `/api/v1/proposals/:id` | Patient | `200` |

### 4.1 Aktifkan / ganti PIN

```http
POST /api/v1/manage-pin
{ "pin": "482913" }
```

```json
{ "status": "success", "message": "PIN disetel" }
```

Bisa dipanggil ulang kapan saja untuk mengganti PIN.

### 4.2 Jadikan Penanggung Jawab

```http
POST /api/v1/links/level
{ "link_id": "5b0c...", "level": "MANAGE_LIMITED" }
```

Link harus milik Patient dan `active`, dan PIN harus sudah aktif (selain itu `409 pin_not_set`).
`POST /links/upgrade { "link_id": ... }` setara. Detail di
[family-link.md §1.4](family-link.md#14-level-izin-123).

### 4.3 Ajukan perubahan

```http
POST /api/v1/proposals
{
  "id": "0192f0a1-...",
  "link_id": "5b0c...",
  "item_id": "0191a3b4-0000-7000-8000-000000000001",
  "field": "SCHEDULE_TIMES",
  "proposed_value": { "times": ["19:00", "07:00"] },
  "pin": "482913"
}
```

```json
// 202
{ "status": "success", "data": { "proposal_id": "0192f0a1-...", "status": "pending", "expires_at": "2026-10-16T07:00:00Z" } }
```

**Kontrak `proposed_value`** (objek JSON tunggal, field lain ditolak):

| `field` | Bentuk | Aturan | Disimpan sebagai |
|---|---|---|---|
| `SCHEDULE_TIMES` | `{ "times": ["07:00", "19:00"] }` | 1–8 jam `HH:mm`, tanpa duplikat | diurutkan: `{"times":["07:00","19:00"]}` |
| `DOSAGE_NOTE` | `{ "dosage_note": "1 tablet sesudah makan" }` | 1–200 karakter setelah trim | di-trim |
| `STOCK_COUNT` | `{ "stock_count": 30 }` | bilangan bulat 0–9999 | apa adanya |

- `id` dibangkitkan klien (UUIDv7). `patient_id` diturunkan dari link, `proposed_by` dari token.
- **Idempoten:** mengirim ulang `id` yang sama (mis. respons 202 hilang di jalan) mengembalikan
  proposal yang sudah ada, tanpa mengecek PIN lagi dan tanpa membuat proposal kedua. `id` yang
  sudah dipakai untuk usulan orang lain → `409 proposal_id_taken`.
- `item_id` tidak dicek kepemilikannya (opak). HP Patient yang menolak item yang tidak dikenal.
- `DOSAGE_NOTE` adalah teks medis yang lewat server. Teks ini hanya transit di kotak surat dan
  tidak pernah masuk `shared_items`, tapi tetap tersimpan di `edit_proposals` (P4).

### 4.4 Daftar proposal pending (Patient)

```json
{
  "status": "success",
  "data": [
    {
      "id": "0192f0a1-...", "patient_id": "01a0e77c-...", "link_id": "5b0c...",
      "proposed_by": "01b1f88d-...", "item_id": "0191a3b4-...",
      "field": "SCHEDULE_TIMES", "proposed_value": { "times": ["07:00", "19:00"] },
      "status": "pending", "created_at": "2026-10-14T07:00:00Z",
      "expires_at": "2026-10-16T07:00:00Z", "resolved_at": null
    }
  ]
}
```

Hanya yang `pending` **dan** belum lewat `expires_at`, urut dari yang paling lama. Selalu array.

### 4.5 Terima / tolak (Patient)

```http
PATCH /api/v1/proposals/0192f0a1-...
{ "decision": "applied" }      // atau "rejected"
```

```json
{ "status": "success", "message": "Keputusan tersimpan" }
```

Kirim `applied` **setelah** perubahan berhasil diterapkan di Room. Proposal yang sudah lewat 48 jam
disimpan `expired` dan dibalas `409 proposal_state`. Setiap keputusan diaudit, dan Penanggung Jawab
menerima push `edit_proposal_result` dengan `data.status`.

### 4.6 Kode error

| HTTP | `code` | Arti |
|---|---|---|
| 400 | `invalid_body` / `validation_error` | body rusak; id bukan UUID; `field` tidak diizinkan; `proposed_value` tidak sesuai kontrak §4.3; PIN di luar 4–12 karakter; `decision` salah |
| 401 | `pin_wrong` | PIN salah. **Bukan** masalah sesi, jadi jangan picu refresh atau logout |
| 403 | `not_manage_link` | link tidak ada, tidak aktif, bukan `MANAGE_LIMITED`, atau bukan milik pemanggil |
| 403 | `forbidden` | Patient lain mencoba memutuskan proposal |
| 404 | `proposal_not_found` | id proposal tidak ada atau bukan UUID |
| 409 | `pin_not_set` | Patient belum mengaktifkan PIN |
| 409 | `proposal_state` | proposal sudah diputuskan, dibatalkan, atau kedaluwarsa |
| 409 | `proposal_id_taken` | id proposal sudah dipakai untuk usulan lain |
| 429 | `pin_rate_limited` | 5 PIN salah dalam 15 menit |

---

## 5. Panduan klien Android

**Penanggung Jawab**

1. Tampilkan "Usulkan perubahan" hanya untuk relasi `MANAGE_LIMITED` (`GET /observed`). `item_id`
   tersedia di respons `/observed/:id/today`.
2. Form: pilih obat, pilih field, isi nilai baru sesuai kontrak §4.3, ketik PIN. Validasi di klien
   dulu.
3. Buat `id` sekali per pengajuan dan pakai lagi saat retry jaringan.
4. `401 pin_wrong` → "PIN salah". Authenticator OkHttp di [auth.md §5](auth.md#5-panduan-klien-android)
   hanya bereaksi ke `token_expired`, jadi aman.
5. `429 pin_rate_limited` → kunci form 15 menit.
6. Push `edit_proposal_result` → tampilkan "Usulan diterima/ditolak/kedaluwarsa".

**Patient**

1. Push `edit_proposal` atau app dibuka → `GET /proposals/pending`.
2. Tampilkan **sebelum vs sesudah** dan nama pengusul.
3. Terima: validasi ulang nilainya, ubah Room, materialisasi ulang **hanya occurrence yang belum
   jatuh tempo**, jadwalkan ulang alarm, lalu `PATCH applied`. Occurrence masa depan yang hilang
   karena jadwal berubah dikirim sekali lagi dengan `notify_observer: false`
   ([sync.md §5](sync.md#5-panduan-klien-android)). Perubahan naik lewat sync biasa.
4. Tolak: `PATCH rejected`. Room tidak disentuh.
5. Menu "Penanggung Jawab": aktifkan PIN (`/manage-pin`), lalu "Jadikan Penanggung Jawab" pada
   relasi aktif. Tampilkan pengingat bahwa PIN harus diberikan langsung, bukan lewat chat.

---

## 6. Pengujian

| Test | Membuktikan |
|---|---|
| `TestManageDB_FailedPinAttemptsPersist_RateLimitAfter5` | (Postgres) 5 PIN salah tersimpan; ke-6 → `pin_rate_limited` walau PIN benar (§14.11) |
| `TestManageDB_RevokeAndDowngrade_CancelPendingProposals` | (Postgres) revoke dan turun level → proposal `cancelled` (§14.11) |
| `TestManageDB_ResolveExpired_PersistsExpired` | (Postgres) keputusan atas proposal > 48 jam ditolak, status `expired` + audit tetap tersimpan |
| `TestManageDB_ApplyAndExpireOverdue` | (Postgres) apply mengabari pengusul; `ExpireOverdue` hanya menyentuh yang pending dan lewat waktu |
| `TestManage_ProposedValue_ValidatedPerField` | bentuk dan rentang per field; field tambahan (mis. nama obat) ditolak |
| `TestManage_CreateProposal_IdempotentRetry` | retry id yang sama tidak menulis apa pun |
| `TestManage_Resolve_AuditsAndNotifiesProposer` | audit `proposal_rejected` dengan `proposal_id` + push hasil |
| `TestManage_ExpireOverdue` | kedaluwarsa diaudit tanpa aktor |
| `TestManage_Resolve_OnlyByPatient`, `..._PinNotSet`, `..._NonManageLinkRejected` | batas wewenang |

---

## 7. Kesesuaian dengan PRD v2

| Aturan PRD | Status |
|---|---|
| Proposal, bukan tulis langsung (§6.4) | ✅ |
| Hanya tiga field (§6.4) | ✅ |
| `proposed_value` divalidasi di server (§6.4) | ✅ |
| PIN tidak dibuat saat register (§5.2) | ✅ |
| Rate limit PIN dicek sebelum bcrypt; PIN salah 6× → ditolak (§12.6, §14.11) | ✅ |
| Notifikasi ke HP Patient lewat outbox yang sudah ada (§5.2) | ✅ |
| 202 `{proposal_id}` (§14.11) | ✅ |
| Hanya Patient yang memutuskan, tanpa auto-apply (§6.4) | ✅ |
| Kedaluwarsa 48 jam → `expired` (§6.4) | ✅ |
| Revoke / turun level → proposal pending `cancelled`, transaksi sama (§12.6, §14.8) | ✅ |
| Applied/rejected masuk `permission_audit` (§12.6) | ✅ |
| Notif hasil ke Penanggung Jawab (§14.11) | ✅ |
| Upgrade mensyaratkan PIN aktif (§12.2) | ✅ |
| Occurrence lama tidak berubah (§6.4) | — tanggung jawab klien |
