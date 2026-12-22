# Audit Kesesuaian Backend dengan PRD v2

**Acuan:** [PRD-v2.md](../../docs/PRD-v2.md) (Draft v2, revisi terakhir 2026-10-01)
**Audit:** 2026-10-14. **Perbaikan:** 2026-10-14, migrasi 00012–00018.
**Cakupan:** seluruh kode di repo ini (`cmd/`, `internal/`, `migrations/`, `contracts/`).

Dokumen ini mencatat apa yang ditemukan saat kode dicocokkan dengan PRD, apa yang sudah
diperbaiki, dan apa yang masih terbuka. Detail perilaku per fitur ada di dokumen masing-masing
(lihat [README.md](README.md)).

---

## 1. Kesimpulan

**Setelah perbaikan, semua 3 temuan tinggi, 15 temuan sedang, dan 18 temuan rendah sudah
ditutup.** Setiap perbaikan dijaga oleh test. Temuan yang hanya muncul dengan semantik
transaksi sungguhan dites langsung ke Postgres.

| Verifikasi | Hasil |
|---|---|
| `go build ./...`, `go vet ./...` | bersih |
| `go test ./...` (termasuk test integrasi Postgres) | 186 lulus |
| Smoke test HTTP end-to-end ke server sungguhan | 32 / 32 skenario lulus |
| Migrasi 00012–00018: `down-to 11` lalu `up` | bersih |

Yang masih terbuka ada di §5: beberapa hal di luar temuan audit, satu pertanyaan desain PRD,
dan pekerjaan di sisi klien Android.

**Sebelum menjalankan server versi ini di database dev, jalankan `make migrate-up`** (DB dev
masih di versi 11).

---

## 2. Status Lampiran A (Tahapan Backend)

| # | Langkah | Status | Catatan |
|---|---|---|---|
| 1 | Server hidup, bisa di-curl | ✅ | `/healthz` (dan `/health`). Config DB fail-fast. |
| 2 | Generated column + test pertama | ✅ | Fungsi `occurrence_status()` dites per cabang. |
| 3 | Fase 1 jadi jujur (Android) | — | Di luar repo ini. |
| 4 | Dua akun, data tidak tercampur | ✅ | Plus satu perangkat aktif per akun dan hapus akun. |
| 5 | Data naik, idempoten | ✅ | Kunci konflik `(patient_id, item_id, due_at)`, baris milik akun lain ditolak per baris. |
| 6 | Server menyimpulkan | ✅ | `swept_at`, `capabilities`, `notify_observer`, `FOR UPDATE SKIP LOCKED`. |
| 7 | HP berdering karena kodemu | ✅ | Outbox dengan lease dan batas percobaan. Verifikasi di HP asli tetap manual. |
| 8 | Keluarga + revoke seketika | ✅ | Rate limit klaim, Patient diberi tahu saat kodenya diklaim, level izin bisa diubah. |
| 9 | Observer melihat kabar Ibu | ✅ | Tanggal lokal Patient, level dibedakan, blok `contact` untuk layar kosong, daftar yang dipantau. |
| 10 | Dipakai keluarga sendiri | ✅ | `/admin/reliability` menghitung kenari yang gagal; `/admin/metrics` untuk metrik §17. |
| 11 | Penanggung Jawab | ✅ | Rate limit PIN benar-benar aktif, nilai divalidasi, audit + notif hasil, sweep kedaluwarsa. |

---

## 3. Temuan dan perbaikannya

### 3.1 Tinggi

| # | Temuan | Perbaikan | Dijaga oleh |
|---|---|---|---|
| H1 | Percobaan PIN yang gagal ikut ter-rollback, jadi rate limit PIN tidak pernah aktif. Unit test lolos karena repo palsunya tidak pernah rollback. | Pola `denied`: transaksi commit, penolakan dikembalikan setelahnya. Baris user Patient dikunci supaya tebakan paralel antre. | `TestManageDB_FailedPinAttemptsPersist_RateLimitAfter5` (Postgres), smoke test |
| H2 | `POST /sync` bisa menimpa occurrence/item milik patient lain lewat jalur `ON CONFLICT (id) DO UPDATE`. | Occurrence: kunci konflik `(patient_id, item_id, due_at)` + pengecekan id per baris; item: `WHERE shared_items.patient_id = excluded.patient_id`. Baris asing masuk `rejected`. | `TestSync_CannotOverwriteOtherPatientsRows`, smoke test |
| H3 | "Hari ini" Observer memakai tanggal UTC. | Tanggal lokal diturunkan dari occurrence Patient sendiri (`local_date + local_label − due_at`), atau `?date=`. | `TestObservedDB_Today_UsesPatientLocalDate` (terbukti merah dengan logika lama) |

### 3.2 Sedang

| # | Temuan | Perbaikan |
|---|---|---|
| M1 | Sweeper membaca ulang semua dosis terlewat sepanjang sejarah di setiap tick. | Kolom `occurrences.swept_at` + index parsial baru; tiap occurrence ditimbang sekali. |
| M2 | `notify_observer` diabaikan. | Sweeper dan layar Observer menghormatinya. |
| M3 | `devices.capabilities` belum ada. | Kolom `text[]`, diisi lewat `POST /devices`; sweeper hanya menyimpulkan untuk device dengan `delivery_state`. |
| M4 | `POST /links/claim` tanpa rate limit. | 5/menit per IP + 20/jam per akun. |
| M5 | Satu perangkat aktif per Patient belum ditegakkan. | Login di HP kedua → `device_active: false`; `POST /devices/activate` memindahkan; sync dari HP nonaktif → `409 device_inactive`. |
| M6 | Level izin tidak dibedakan, tidak ada riwayat, tidak ada cara mengubah level. | `item_id`/`public_label` hanya untuk `VIEW_FULL` ke atas; `GET /observed/:id/history` (7 hari untuk Basic, 90 untuk Full); `POST /links/level`; turun dari `MANAGE_LIMITED` membatalkan proposal pending. |
| M7 | Respons Observer tidak bisa menjelaskan layar kosong. | Blok `contact`: `state` (`OK`/`CONTACT_LOST`/`NO_ACTIVE_DEVICE`/`NEVER_SYNCED`), `last_seen_at`, `last_sync_at`, `horizon_until`, `schedule_covers_date`. |
| M8 | Daftar Observer tanpa nama dan tanpa "terakhir membuka data". | `observer_name` + `family_links.last_viewed_at` (diisi tiap bacaan Observer, paling sering 1×/menit). |
| M9 | Patient tidak diberi tahu saat kodenya diklaim. | Outbox `link_claimed` dalam transaksi klaim. |
| M10 | Proposal: tanpa audit, tanpa notif hasil, nilai tidak divalidasi, kedaluwarsa tidak di-sweep. | Audit `proposal_applied/rejected/expired` (+ kolom `proposal_id`), outbox `edit_proposal_result`, validasi bentuk + rentang per field, Janitor 5 menit. Plus idempotensi `POST /proposals`. |
| M11 | Hapus akun belum ada. | `DELETE /me` (konfirmasi password), `users.deleted_at`, purge permanen setelah 30 hari. |
| M12 | Kunci konflik sync berbeda dari PRD; baris rusak dibalas 500. | Kunci PRD; validasi per baris → `400 validation_error` yang menyebut baris rusaknya. |
| M13 | `occurrence_status()` tidak pernah dites langsung. | Test per cabang. |
| M14 | Observer tidak bisa mendaftar orang yang dia pantau. | `GET /observed`; balasan klaim memuat `patient_id` + `patient_name`. |
| M15 | Kenari yang tidak berbunyi tidak tercatat, sehingga keandalan terlihat lebih tinggi. | `fired_at` boleh NULL (laporan "terlewat"); agregasi menghitung `missed` di penyebut. |

### 3.3 Rendah

| # | Temuan | Perbaikan |
|---|---|---|
| L1 | Tanpa `_ "time/tzdata"`. | Ditambahkan di `cmd/api/main.go`. |
| L2 | `/health`, bukan `/healthz`. | Keduanya tersedia. |
| L3 | Kredensial DB default di kode. | `DB_HOST/USER/PASSWORD/NAME` wajib; server menolak start tanpa itu. |
| L4 | Status diturunkan di Go oleh sweeper. | Sweeper memakai `occurrence_status()`. |
| L5 | `SKIP LOCKED` tidak dipakai / tidak efektif. | Sweeper `FOR UPDATE OF o SKIP LOCKED`; outbox diklaim lewat `UPDATE ... RETURNING` dengan lease 2 menit. |
| L6 | UUIDv4 untuk baris buatan server. | UUIDv7 (`newID()`) di link, audit, PIN, proposal, outbox. |
| L7 | `ErrAlreadyMonitored` tidak pernah dipakai. | Klaim/approve pasangan yang sudah aktif → `409 link_conflict`; kode tidak terbakar. |
| L8 | Kode undangan tidak dinormalisasi. | Huruf kecil, spasi, dan `-` diterima. |
| L9 | Upgrade tidak mengecek PIN. | `409 pin_not_set`. |
| L10 | Method repo duplikat. | Dihapus. |
| L11 | Endpoint uji FCM terpasang. | Hanya aktif dengan `ENABLE_DEBUG_ENDPOINTS=true`. |
| L12 | `acknowledged_at`, `escalation_level` belum ada. | Ditambahkan di `notification_outbox` (nullable, belum dipakai). |
| L13 | Outbox tanpa batas percobaan; hitungan sweeper tidak akurat. | `abandoned_at` setelah 12 percobaan (~4 jam); `Enqueue` melaporkan baris baru saja. |
| L14 | Admin ikut meminta `X-Device-ID`. | Route admin dipasang sebelum middleware device. Dijaga test route. |
| L15 | `patient_id` tidak divalidasi. | `400 validation_error`. |
| L16 | Log campuran. | `slog` di semua log runtime (dengan `request_id` di middleware); logger GORM hanya mencatat query lambat/error. |
| L17 | Bentuk error tidak seragam; pesan DB bocor. | Helper `jsonErr`/`badBody`/`internalError`; semua error punya `code`, 500 tidak membawa detail. |
| L18 | Status `expired` saat klaim ter-rollback. | Pola `denied`. Dijaga `TestLinkDB_ClaimExpiredCode_PersistsExpiredStatus`. |

---

## 4. Penyimpangan dari teks PRD yang disengaja

Ditulis supaya tidak "diperbaiki" kembali ke bunyi PRD.

| Hal | PRD | Implementasi | Alasan |
|---|---|---|---|
| `status` | Fungsi SQL (revisi 2026-10-01) | `occurrence_status()` STABLE | Sudah sesuai revisi. |
| Sweeper | `outcome = 'NONE'` | `outcome IN ('NONE','SNOOZED')` | Dosis yang ditunda lalu dibiarkan diturunkan `occurrence_status()` menjadi MISSED/UNREMINDED; keluarga harus tetap dikabari. |
| Sweeper | — | Dosis yang jendelanya tutup > 24 jam lalu ditimbang tanpa dikabarkan | Unggah awal membawa 30 hari riwayat (§14.6); keluarga tidak boleh dibanjiri kabar lama. |
| `device_id` di body sync | Ada di §14.9 | Diambil dari token | Mencegah IDOR. |
| Zona waktu di server | Tidak ada | Tetap tidak disimpan; tanggal lokal diturunkan dari data occurrence | Konsisten dengan §6.2: aritmetika di atas data klien, tanpa `LoadLocation`. |
| `canary_pings`, `/admin/metrics` | Tidak ada di §5.2 | Ada | Dibutuhkan Lampiran A #10 dan §17. Tidak memuat data medis. |
| Admin | Tanpa model akun admin (§22) | `X-Admin-Key`, fail-closed | Pengaman minimal. |
| Reject link | "dihapus" | `status='revoked'` + audit | Jejak audit tetap ada (§12.6). |
| Hapus akun | — | Email tetap terpakai 30 hari | Ruang pemulihan manual oleh support; ganti email memang belum ada (§22). |
| `permission_audit.proposal_id` | Tidak ada | Ada | Audit proposal butuh referensi ke proposal-nya (§12.6). |
| Kesimpulan sweeper | Langsung dari data server saat jendela tutup (§12.5, §14.10) | Hanya dari data segar (`users.last_sync_at ≥` jendela tutup). Data basi → FCM `sync_request` → tanpa jawaban 10 menit → `NO_REPORT` → `LATE_REPORT` saat data masuk | Keputusan atas §5.1 (2026-10-22, opsi D). P2 dan §17 sama-sama terpenuhi: tidak ada tuduhan dari data basi, kabar pertama ≈ 12 menit paling lambat. Lihat [notification.md §1.3](notification.md#13-data-segar-minta-sync-kabar-susulan-p2). |
| Bentuk diam (§9.4) | Tiga: MISSED, UNREMINDED, CONTACT_LOST | + `NO_REPORT` (tingkat dosis, "belum ada kabar") dan kabar susulan `LATE_REPORT` | Server tidak boleh berpura-pura tahu. Adherence dan % UNREMINDED tidak menghitung `NO_REPORT`. |

---

## 5. Yang masih terbuka

### 5.1 Pertanyaan desain untuk PRD

~~**Kesimpulan sweeper dari data server yang basi.**~~ **Diputuskan 2026-10-22 (opsi D) dan sudah
diterapkan** (migrasi 00019): sweeper hanya menyimpulkan dari data segar, meminta HP sync lewat
FCM, dan mengabarkan "belum ada kabar" lalu kabar susulan kalau HP tidak menjawab. Lihat §4 dan
[notification.md §1.3](notification.md#13-data-segar-minta-sync-kabar-susulan-p2).

~~Teks PRD §9.4 & §17 belum diperbarui.~~ **Disinkronkan 2026-12-18** di
[PRD-v2.md](../../docs/PRD-v2.md) (§9.4 Empat Bentuk Diam + `NO_REPORT`/`LATE_REPORT` + wording
offline `dose_due`, dan §17 metrik delay kabar pertama < 15 menit).

### 5.2 Sisa pekerjaan backend *(diperbarui 2026-12-18, skema v34)*

- ~~Adherence di riwayat belum mengecualikan obat yang diarsipkan (§8.5).~~ **Selesai 2026-12-18:**
  `ObservedService.History` melewati `shared_items.is_active = false` (selaras `OccurrenceDao.observeDaySummaries` di Android).
- ~~Daftar `GET /observed` belum memuat status ringkas "2/3 hari ini" (§12.7).~~ **Selesai:**
  digantikan oleh `GET /api/v1/family/overview` yang mengembalikan `observers`, `observed`,
  `observed_today`, `summary`, dan `alerts_read_at` dalam 1 request HTTP.
- ~~Berkas `contracts/golden/` untuk kontrak baru belum ada (§13.2 butir 4).~~ **Selesai 2026-12-18:**
  `sync_request.json`, `sync_response.json`, `control_visit.json`, `observed_today.json`,
  `observed_history.json`, `create_proposal_request.json`, dan `proposed_values.json` ditambahkan
  dan diverifikasi oleh `model/contracts_test.go` serta `service/contracts_test.go`.
- ~~Isolasi test sweeper (`TestSweeper_*`).~~ **Selesai 2026-12-18:** `setupTestDB` memakai
  `testdb.Tx` agar tidak berbenturan dengan paket test paralel di `database_app_kita_test`.
- Pekerjaan hardening auth/email di [auth.md §8](auth.md#8-belum-dikerjakan): rotasi key multi-key,
  introspeksi internal, batas konkurensi `bcrypt`, webhook status email Resend, dan verifikasi
  domain pengirim. *(Connection pool, `TrustProxy` loopback, serta janitor `refresh_tokens` &
  `device_transfers` sudah selesai.)*
- Koleksi Postman belum memuat endpoint terbaru (email OTP, transfer, control visits, E2EE,
  `/family/overview`, `/observed/:patient_id/offline-mute`).

> **Catatan perkembangan pasca-audit awal (migrasi `00020–00034`):** ditambahkan username, template
> notifikasi + metadata dialog, prioritas item, device transfer terenkripsi, email OTP, `alerts_read_at`,
> jadwal kontrol dokter (`control_visits`), Family E2EE (Ed25519 + X25519 HPKE), pengingat aktif
> `dose_due` berbasis urgensi + `CollapseKey`/TTL, serta wording offline jujur + auto-reset
> `muted_while_offline`.

### 5.3 Kewajiban klien Android *(seluruh item di bawah sudah terintegrasi di `app_kita`)*

| Kewajiban | Dokumen |
|---|---|
| Kirim `capabilities: ["delivery_state"]` di `POST /devices` (tanpa itu sweeper tidak menyimpulkan apa pun) | [notification.md](notification.md#3-device-dan-token-fcm) |
| Tangani `device_active: false` saat login → tanya "Pindahkan pengingat ke HP ini?" → `POST /devices/activate` | [auth.md](auth.md#5-panduan-klien-android) |
| Tangani `409 device_inactive` dari `/sync` | [sync.md](sync.md#43-error) |
| Occurrence masa depan yang dihapus karena jadwal berubah: kirim ulang dengan `notify_observer: false` | [sync.md](sync.md#5-panduan-klien-android) |
| Laporkan kenari yang terlewat (`fired_at: null`) | [canary.md](canary.md#6-panduan-klien-android) |
| Bentuk `proposed_value` per field | [manage.md](manage.md#43-ajukan-perubahan) |
| Tangani FCM data message `sync_request`: expedited work → `POST /sync` (boleh kosong), tanpa tampilan | [sync.md](sync.md#5-panduan-klien-android) |
| Batch sync yang dipecah: occurrence terbaru di request pertama | [sync.md](sync.md#5-panduan-klien-android) |
| Tampilkan `NO_REPORT` netral dan ganti dengan `LATE_REPORT` (tag notifikasi = `occurrence_id`) | [notification.md](notification.md#6-payload-fcm-untuk-android) |
