# Sync: Data Naik dari HP Patient

Dokumen ini menjelaskan bagaimana jadwal dan status dosis Patient naik ke server, dan kenapa
bentuknya begitu. Acuan PRD: §5.2, §6.1, §6.3, §12.4, §14.9.

**Ringkasan:**

- **Push-only.** HP Patient mengirim, server menyimpan. Patient **tidak pernah** menarik data dari
  server, karena Room di HP adalah sumber kebenaran.
- **Satu endpoint, satu transaksi:** `POST /api/v1/sync`. Satu baris rusak membatalkan seluruh
  batch, dan balasannya `400` yang menyebut baris mana yang rusak.
- **Idempoten per slot jadwal** `(patient_id, item_id, due_at)`, sesuai kunci di PRD.
- **Anti data basi.** Occurrence dengan `client_rev` yang tidak lebih besar dari yang tersimpan
  ditolak dan dilaporkan di `rejected`.
- **Hanya penulis tunggal.** Baris milik akun lain tidak pernah bisa ditimpa, dan hanya device
  **aktif** akun itu yang boleh sync (§12.4).
- Server **tidak** memegang nama obat, dosis, stok, atau aturan jadwal (P4).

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

### 1.1 Kenapa push-only

Sync dua arah butuh kursor delta, tombstone, paginasi, `410 resync_required`, dan logika
"terapkan delta ke Room". Semua itu tidak dibutuhkan selama Patient tidak pernah membaca balik
dari server (§12.4). Yang tersisa hanya satu upsert idempoten.

Harganya: Patient yang memasang ulang aplikasi tidak bisa memulihkan riwayat dari server.
Pemulihannya lewat export/import lokal (§8.5).

Pengecualian tunggal adalah proposal dari Penanggung Jawab, objek kecil yang ditarik eksplisit.
Lihat [manage.md](manage.md).

### 1.2 Server tidak menghitung jadwal

Klien yang mematerialisasi slot (`dueAtUtc`, `localDate`, `localTimeLabel`) dari aturan jadwal.
Server hanya menerima hasilnya. Dua mesin recurrence pasti berselisih soal DST, interval, atau
lintas tengah malam, dan di produk ini selisih itu berbentuk tuduhan palsu (P5, §6.2).

### 1.3 Dua sumbu, bukan satu status

| Sumbu | Nilai | Artinya |
|---|---|---|
| `delivery_state` | `UNKNOWN` \| `SHOWN` \| `SUPPRESSED` | Apakah pengingat sampai ke mata pengguna |
| `outcome` | `NONE` \| `TAKEN` \| `SKIPPED` \| `SNOOZED` | Apa yang pengguna lakukan |

`status` **bukan kolom**. Ia dihitung setiap kali dibaca oleh fungsi SQL `occurrence_status(...)`:

```
outcome = TAKEN                         → TAKEN
outcome = SKIPPED                       → SKIPPED
now() < due_at + window_min             → PENDING
delivery_state = SHOWN                  → MISSED       (ada bukti diberi tahu)
selain itu                              → UNREMINDED   (pengingat gagal tampil)
```

Karena tidak ada kolom `status`, database secara fisik tidak bisa menyimpan `MISSED` tanpa bukti
notifikasi (P2, §6.1). `SNOOZED` yang dibiarkan sampai jendela tutup menjadi `MISSED` atau
`UNREMINDED`.

### 1.4 `client_rev`: siapa yang lebih baru

Setiap perubahan lokal menaikkan `clientRev` di Room. Server hanya menimpa occurrence kalau
`client_rev` kiriman **lebih besar** dari yang tersimpan. Paket lama yang datang terlambat tidak
bisa memundurkan data.

### 1.5 Kepemilikan id

Id dibangkitkan klien, jadi server tidak boleh percaya bahwa id kiriman memang milik pengirimnya.
Observer, misalnya, menerima `occurrence_id` milik Patient dari layar Observer. Aturannya:

| Kiriman | Hasil |
|---|---|
| Id baru | Disimpan atas nama akun pengirim |
| Id yang sudah ada, milik akun ini, slot sama | Diperbarui kalau `client_rev` lebih besar, selain itu `rejected` |
| Id baru untuk slot yang sudah ada (mis. setelah reinstall) | Baris lama di slot itu diperbarui; id lama dipertahankan |
| Id yang sudah dipakai akun lain | `rejected`, baris aslinya tidak disentuh |
| Id yang sudah dipakai untuk slot lain | `rejected` (bug klien) |
| Item dengan id milik akun lain | `rejected`, label aslinya tidak disentuh |

---

## 2. Skema database

Migrasi: [00003](../migrations/00003_create_shared_items.sql),
[00004](../migrations/00004_create_occurrences.sql),
[00006](../migrations/00006_add_horizon_until.sql),
[00007](../migrations/00007_add_last_sync_at.sql),
[00013](../migrations/00013_add_occurrence_swept_at.sql).

```
shared_items   id (dari klien), patient_id → users, public_label, is_active, priority, updated_at
occurrences    id (dari klien), patient_id → users, item_id (opak, tanpa FK), due_at,
               window_min, local_label, local_date, delivery_state, fired_at,
               outcome, acted_at, notify_observer, origin_device → devices, client_rev,
               swept_at (diisi sweeper, bukan klien)
               UNIQUE (patient_id, item_id, due_at)
users          + horizon_until, last_sync_at
```

| Objek | Kenapa |
|---|---|
| Tidak ada `name`/`dosage`/`stock`/`schedule` di `shared_items` | P4. Satu-satunya teks bebas adalah `public_label`, opsional, diketik Patient sendiri |
| `item_id` tanpa FK | Occurrence boleh naik sebelum item-nya, dan item yang dihapus tidak boleh menghapus riwayat |
| `CHECK` pada `delivery_state` dan `outcome` | Nilai di luar enum ditolak DB (lapis kedua setelah validasi service) |
| `UNIQUE (patient_id, item_id, due_at)` | Satu slot jadwal = satu baris; juga kunci konflik upsert |
| `idx_occ_sweep` | Index parsial untuk sweeper ([notification.md](notification.md#4-sweeper)) |
| `occurrence_status()` STABLE | Satu-satunya tempat logika status di server |
| `reported_status()` STABLE (00019) | `occurrence_status()` + kesegaran data: `NO_REPORT` selama HP belum sync sejak jendela tutup. Dipakai sweeper, layar Observer, dan metrik ([notification.md §1.3](notification.md#13-data-segar-minta-sync-kabar-susulan-p2)) |
| `users.horizon_until` | Sampai kapan klien sudah menaikkan jadwal. Sweeper tidak menyimpulkan apa pun di luar horizon ini (§9.4) |

---

## 3. Implementasi

### 3.1 Peta file

| File | Tanggung jawab |
|---|---|
| [internal/handler/sync_handler.go](../internal/handler/sync_handler.go) | HTTP. `patient_id` dan `device_id` diambil dari token |
| [internal/service/sync_service.go](../internal/service/sync_service.go) | Validasi per baris, batas batch, batas horizon |
| [internal/repository/sync_repository.go](../internal/repository/sync_repository.go) | Satu transaksi: cek device aktif, upsert item + occurrence, update `users` dan `devices` |
| [internal/repository/occurrence_repository.go](../internal/repository/occurrence_repository.go) | Upsert per slot dengan guard `client_rev`, query untuk sweeper dan Observer |
| [internal/repository/shared_item_repository.go](../internal/repository/shared_item_repository.go) | Upsert item dengan guard kepemilikan |
| [internal/model/occurrence.go](../internal/model/occurrence.go), [shared_item.go](../internal/model/shared_item.go), [sync.go](../internal/model/sync.go), [date_only.go](../internal/model/date_only.go) | Model + DTO. `DateOnly` memaksa `local_date` berformat `YYYY-MM-DD` |
| [contracts/golden/](../contracts/golden/) | Bentuk JSON bersama Android |

### 3.2 Alur

```
POST /api/v1/sync  (RequireDeviceID → RequireAuth → RequireActiveSession)
  └─ handler: patient_id = token.sub, device_id = token.did
  └─ service: validasi seluruh batch → 400 kalau ada baris rusak (repo tidak dipanggil)
  └─ repository, SATU transaksi:
       ├─ device harus aktif & milik akun ini (FOR SHARE)   → selain itu 409 device_inactive
       ├─ tiap item:  patient_id dipaksa dari token, updated_at = now
       │              ON CONFLICT (id) DO UPDATE ... WHERE shared_items.patient_id = excluded.patient_id
       │              RowsAffected = 0 → rejected
       ├─ baca baris yang sudah ada untuk semua id occurrence di batch (satu query)
       ├─ tiap occurrence: patient_id + origin_device dipaksa dari token
       │     id dipakai akun lain / slot lain → rejected
       │     ON CONFLICT (patient_id, item_id, due_at) DO UPDATE ...
       │       WHERE excluded.client_rev > occurrences.client_rev
       │     RowsAffected = 0 → rejected
       ├─ UPDATE users   SET horizon_until, last_sync_at = now
       └─ UPDATE devices SET last_seen_at = now
     error DB di mana pun → ROLLBACK semuanya
  └─ 200 { accepted, rejected }
```

`patient_id`, `origin_device`, `updated_at`, dan `swept_at` yang dikirim di body **diabaikan**.

---

## 4. Kontrak API

### 4.1 Request

```http
POST /api/v1/sync
Authorization: Bearer <access_token>
X-Device-ID: 0191a3b4-0000-7000-8000-000000000004
Content-Type: application/json

{
  "horizon_until": "2026-10-28T00:00:00Z",
  "items": [
    {
      "id": "0191a3b4-0000-7000-8000-000000000001",
      "public_label": "Obat Tekanan Darah",
      "is_active": true,
      "priority": "URGENT"
    }
  ],
  "occurrences": [
    {
      "id": "0191a3b4-0000-7000-8000-000000000003",
      "item_id": "0191a3b4-0000-7000-8000-000000000001",
      "due_at": "2026-10-01T00:00:00Z",
      "window_min": 120,
      "local_label": "07:00",
      "local_date": "2026-10-01",
      "delivery_state": "SHOWN",
      "fired_at": "2026-10-01T00:01:12Z",
      "outcome": "TAKEN",
      "acted_at": "2026-10-01T00:05:00Z",
      "notify_observer": true,
      "client_rev": 3
    }
  ]
}
```

| Field | Wajib | Aturan |
|---|---|---|
| `horizon_until` | ya | RFC 3339, tidak boleh lampau, maksimal 60 hari ke depan. Biasanya `sekarang + 14 hari` |
| `items` | tidak | maksimal 500 per batch |
| `items[].id` | ya | UUID, sama persis dengan `Medication.id` di Room |
| `items[].public_label` | tidak | maksimal 100 karakter; `null` = tidak ada label untuk keluarga |
| `items[].is_active` | ya | `false` untuk obat yang diarsipkan |
| `items[].priority` | tidak | `NORMAL` \| `IMPORTANT` \| `URGENT`. Tidak dikirim = baris baru `NORMAL`, baris lama tidak diubah (app lama tidak mereset obat URGENT). Bukan data medis: hanya tingkat pengingat, dipakai memilih template & channel notifikasi keluarga ([notification.md §10.3](notification.md#103-prioritas-dan-varian-urgent)) |
| `occurrences` | tidak | maksimal 1000 per batch |
| `occurrences[].id`, `item_id` | ya | UUID |
| `occurrences[].due_at` | ya | UTC absolut, hasil hitung klien |
| `occurrences[].window_min` | ya | 1–1440 |
| `occurrences[].local_label` | ya | `"HH:mm"` 24 jam, mis. `"07:00"` (bukan `"7:00"`) |
| `occurrences[].local_date` | ya | `YYYY-MM-DD` tanggal lokal Patient |
| `occurrences[].delivery_state` | ya | `UNKNOWN` \| `SHOWN` \| `SUPPRESSED` |
| `occurrences[].outcome` | ya | `NONE` \| `TAKEN` \| `SKIPPED` \| `SNOOZED` |
| `occurrences[].fired_at`, `acted_at` | tidak | `null` kalau belum terjadi |
| `occurrences[].notify_observer` | ya | `false` = dosis ini tidak dikabarkan dan tidak tampil ke Observer |
| `occurrences[].client_rev` | ya | ≥ 0, naik setiap perubahan lokal |

`local_date` + `local_label` juga dipakai server untuk menurunkan tanggal "hari ini" Patient di
layar Observer ([family-link.md](family-link.md#45-status-harian-patient-observer)). Keduanya
harus jam dinding Patient yang sebenarnya.

Contoh per objek ada di [contracts/golden/](../contracts/golden/). Berkas itu dibaca oleh test Go
([contracts_test.go](../internal/model/contracts_test.go)) dan seharusnya juga oleh test Kotlin.

### 4.2 Response

```json
{
  "status": "success",
  "data": {
    "accepted": 2,
    "rejected": []
  }
}
```

- `accepted` = jumlah item + occurrence yang tertulis.
- `rejected` = id item/occurrence yang tidak ditulis (lihat §1.5). Selalu array.

### 4.3 Error

| HTTP | `code` | Penyebab |
|---|---|---|
| 400 | `invalid_body` | JSON rusak, termasuk `local_date` yang bukan `YYYY-MM-DD` |
| 400 | `validation_error` | baris rusak; `message` menyebut posisinya, mis. `occurrences[3] (0191...): local_label harus berformat "HH:mm"` |
| 401 | (auth) | lihat [auth.md §3.4](auth.md#34-kode-error) |
| 409 | `device_inactive` | akun ini aktif di HP lain; HP ini harus "dipindahkan" dulu (`POST /devices/activate`) |
| 500 | `internal_error` | kesalahan server; seluruh batch di-rollback |

---

## 5. Panduan klien Android

1. **Pemicu** (§14.9): perubahan lokal, app dibuka, WorkManager setiap 4 jam, jaringan pulih,
   dan FCM data message `sync_request` (lihat butir 10).
2. **Kumpulkan** item dan occurrence yang `syncedAt == null` atau `clientRev` berubah sejak sync
   terakhir. Item dan occurrence boleh dalam satu batch. Kalau batch harus dipecah, kirim
   occurrence **terbaru lebih dulu** (urut `due_at` menurun): server menganggap data segar sejak
   request pertama diterima, jadi dosis hari ini tidak boleh tertinggal di request berikutnya
   ([notification.md §4.3](notification.md#43-batasan-yang-diketahui)).
3. **Respons 200:**
   - id di luar `rejected` → set `syncedAt`.
   - id di `rejected` → server tidak menulisnya. Untuk penulis tunggal, ini hampir selalu berarti
     respons sync sebelumnya hilang di jalan (server sudah punya revisi itu), jadi aman ditandai
     tersinkron. Kalau terus berulang untuk id yang sama, catat sebagai bug klien.
4. **400:** perbaiki baris yang disebut `message`, jangan retry batch yang sama.
5. **409 `device_inactive`:** jangan retry. Tampilkan "Pengingat aktif di HP lain. Pindahkan ke HP
   ini?" ([auth.md §5](auth.md#5-panduan-klien-android)).
6. **5xx / jaringan:** jangan tandai apa pun, kirim ulang batch utuh nanti dengan backoff.
7. **Unggah awal** (§14.6): occurrence 14 hari ke depan + 30 hari ke belakang, dengan
   `horizon_until = sekarang + 14 hari`. Pecah per 1000 occurrence. Riwayat lama tidak akan
   memicu kabar ke keluarga ([notification.md §4](notification.md#4-sweeper)).
8. **Jadwal berubah** (termasuk proposal yang diterapkan): occurrence **masa depan** yang hilang
   dari Room harus dikirim sekali lagi dengan `notify_observer: false` dan `client_rev` dinaikkan.
   Tanpa itu, server masih memegang slot lama dan akan mengabarkan keluarga bahwa dosis "terlewat".
   Occurrence yang sudah lewat tidak boleh diubah (§6.4).
9. **Jangan kirim** nama obat, dosis, catatan, foto, atau stok (P4).
10. **`sync_request`** (FCM data message, `data.type = "sync_request"`, tidak tampil): server
    meminta bukti data segar karena jendela dosis baru tutup dan HP belum sync sejak itu.
    - Di `onMessageReceived`, jadwalkan `OneTimeWorkRequest` **expedited** yang langsung
      `POST /sync`. Jangan tampilkan notifikasi.
    - Kirim walau tidak ada perubahan lokal: `{"horizon_until": ..., "items": [], "occurrences": []}`
      sah dan memperbarui `last_sync_at`. Tanpa jawaban dalam 10 menit, keluarga menerima "belum
      ada kabar" (`NO_REPORT`) untuk dosis itu.
    - Pesan punya TTL 10 menit; kalau HP baru online sesudahnya, pemicu "jaringan pulih" yang
      mengirim datanya, dan keluarga menerima kabar susulan.

---

## 6. Pengujian

```bash
make db-up && make test
```

| Test | Membuktikan |
|---|---|
| `model/contracts_test.go` | JSON golden bisa di-decode dan di-encode balik identik; `local_date` berisi timestamp ditolak |
| `repository/occurrence_status_test.go` | `occurrence_status()` untuk setiap cabang, termasuk SNOOZED |
| `repository/occurrence_repository_test.go` | upsert idempoten, `client_rev` basi ditolak, query sweeper |
| `repository/sync_ownership_test.go` | baris milik akun lain tidak bisa ditimpa (H2); slot sama dengan id baru memperbarui baris lama; id untuk slot lain ditolak per baris; device nonaktif / milik akun lain ditolak |
| `repository/sync_repository_test.go` | `patient_id`/`origin_device` dari token, timestamp `users`/`devices` diperbarui, satu baris rusak me-rollback semuanya |
| `service/sync_service_test.go` | validasi per baris dan batas batch, repo tidak dipanggil untuk batch tidak sah |

Test repository butuh Postgres (`database_app_kita_test`) dan otomatis di-skip kalau DB tidak
bisa dijangkau.

---

## 7. Kesesuaian dengan PRD v2

| Aturan PRD | Status |
|---|---|
| Push-only, Patient tidak menarik (§12.4) | ✅ |
| Satu transaksi, satu baris rusak → rollback (§14.9) | ✅ dibalas 400 yang menyebut barisnya |
| `ON CONFLICT (patient_id, item_id, due_at)` (§14.9) | ✅ |
| Tolak `client_rev <=` tersimpan (§14.9) | ✅ |
| Update `horizon_until`, `last_sync_at`, `last_seen_at` (§14.9) | ✅ |
| Patient satu-satunya penulis datanya (§12.4) | ✅ |
| Satu perangkat aktif per Patient (§12.4) | ✅ |
| `device_id` dari token, bukan body | ✅ lebih ketat dari PRD |
| Status turunan lewat fungsi SQL (§6.1) | ✅ |
| Tidak ada kolom medis (P4, §5.3) | ✅ |
| Endpoint sync < 500 ms p95 untuk 100 occurrence (§15) | ? belum diukur; upsert per baris dalam satu transaksi |

**Belum dikerjakan:** pengukuran performa batch. *(Berkas golden untuk `SyncRequest`, `SyncResponse`, `ControlVisit`, `ObservedToday`, `ObservedHistory`, `CreateProposalRequest`, dan `proposed_values` sudah ditambahkan di `contracts/golden/`.)*
