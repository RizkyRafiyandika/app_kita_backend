# Checklist Setup: Yang Masih Perlu Dikerjakan

Daftar langkah di luar kode backend supaya sistem notifikasi benar-benar jalan dari HP Patient
sampai HP keluarga. Dicek langsung pada **2026-10-22**: kredensial, konfigurasi, dan isi repo
Android, bukan dari ingatan.

**Ringkasnya:** backend dan kredensial FCM-nya siap. Yang belum ada adalah **seluruh sisi FCM di
Android**, ditambah dua langkah kecil di backend lokal.

---

## Daftar isi

1. [Sudah dicek dan aman](#1-sudah-dicek-dan-aman)
2. [Backend lokal](#2-backend-lokal)
3. [Firebase Console](#3-firebase-console)
4. [Android](#4-android)
5. [Uji end-to-end di HP asli](#5-uji-end-to-end-di-hp-asli)
6. [PRD dan keputusan produk](#6-prd-dan-keputusan-produk)
7. [Sebelum deploy ke server](#7-sebelum-deploy-ke-server)

---

## 1. Sudah dicek dan aman

| Hal | Hasil |
|---|---|
| Kredensial FCM backend (`serviceAccountKey.json`) | ✅ Service account project **`app-kita-cb311`**. Dry-run ke FCM lolos autentikasi: FCM menolak token palsu dengan "not a valid FCM registration token", jadi kredensial dan izinnya benar |
| `jwt_private.pem` | ✅ Ada |
| Secret tidak ikut git | ✅ `serviceAccountKey.json`, `*.pem`, dan `.env` ada di `.gitignore` |
| Test backend | ✅ 209 lulus, 0 di-skip (termasuk integrasi Postgres), migrasi 00019 lulus round-trip |

---

## 2. Backend lokal

- [ ] **Naikkan skema DB dev.** DB `database_app_kita` masih di versi **11**, kode sekarang butuh
      **19**. Server versi ini akan error di query sweeper sampai migrasi dijalankan.
      ```bash
      make db-up                     # kalau container belum jalan
      # opsional, cadangkan dulu:
      docker exec postgres_app_kita pg_dump -U postgres database_app_kita > backup-v11.sql
      make migrate-up
      make migrate-status            # harus sampai 00019
      ```
- [ ] **Isi `ADMIN_API_KEY` di `.env`.** Saat ini belum ada, jadi `/api/v1/admin/reliability` dan
      `/admin/metrics` selalu menolak (fail-closed).
      ```bash
      echo "ADMIN_API_KEY=$(openssl rand -hex 32)" >> .env
      ```
- [ ] `ENABLE_DEBUG_ENDPOINTS=true` **hanya** kalau mau mengetes push manual ke HP sendiri
      ([notification.md §7](notification.md#7-endpoint-uji-coba)). Matikan lagi sesudahnya.
- [ ] `make run`, lalu `curl localhost:8080/healthz`.

---

## 3. Firebase Console

Project: **`app-kita-cb311`** (project yang dipakai service account backend).

- [ ] **Daftarkan app Android** di project itu dengan package name **`com.appkita.app`**, lalu
      unduh `google-services.json` ke `app_kita/app/`. File ini **belum ada** di repo Android.
- [ ] **Pastikan project-nya sama.** Kalau `google-services.json` berasal dari project lain, semua
      push gagal dengan `SENDER_ID_MISMATCH`, dan worker menghapus token itu sebagai "token mati".
      Cek: `project_info.project_id` di `google-services.json` harus `app-kita-cb311`.
- [ ] **Firebase Cloud Messaging API (V1)** aktif (Project settings → Cloud Messaging). Backend
      memakai API V1 lewat Admin SDK; Legacy API tidak dibutuhkan.
- [ ] Kalau `serviceAccountKey.json` pernah terkirim lewat chat atau email, buat key baru di
      Project settings → Service accounts, lalu hapus key lama.

---

## 4. Android

Kondisi repo `app_kita` saat ini: UI Compose + Room saja. **Belum ada** Firebase Messaging,
`FirebaseMessagingService`, WorkManager, alarm, maupun lapisan jaringan. Di
`gradle/libs.versions.toml` hanya ada `firebase-firestore-ktx`, sisa rencana v1 yang tidak
dipakai di kode.

Urutan di bawah adalah urutan kerja. Butir yang ditandai **(baru)** muncul karena perubahan opsi D.

### 4.1 Fondasi

- [ ] Plugin `com.google.gms.google-services` + dependency `firebase-messaging` (lewat Firebase
      BoM). Hapus `firebase-firestore-ktx` kalau memang tidak dipakai.
- [ ] Lapisan jaringan (Retrofit/OkHttp) yang selalu mengirim `X-Device-ID` dan
      `Authorization: Bearer`. Simpan refresh token terenkripsi (Keystore), access token di memori
      saja ([auth.md](auth.md#5-panduan-klien-android)).
- [ ] Login: kalau balasannya `device_active: false`, tanya "Pindahkan pengingat ke HP ini?" lalu
      panggil `POST /devices/activate`.

### 4.2 Notifikasi

- [ ] Izin `POST_NOTIFICATIONS` (wajib diminta saat runtime di Android 13+; minSdk 32 berarti
      sebagian HP tidak butuh, tapi deklarasi tetap ada).
- [ ] `FirebaseMessagingService`:
  - `onNewToken` → `POST /devices` dengan `fcm_token`.
  - `onMessageReceived` → bedakan dengan `data.type`
    ([notification.md §6](notification.md#6-payload-fcm-untuk-android)).
- [ ] `POST /devices` dengan **`capabilities: ["delivery_state"]`**. Panggil setelah login, setiap
      app dibuka, setiap `onNewToken`, dan setiap izin berubah. Tanpa capability ini, sweeper
      **tidak pernah** mengabarkan apa pun untuk HP itu.
- [ ] Notification channel terpisah untuk kabar ke keluarga. `UNREMINDED` dan `NO_REPORT` tidak
      boleh tampil seperti `MISSED` (§16.1).
- [ ] **(baru)** `data.type = "sync_request"` di HP Patient:
  - **jangan tampilkan apa pun**;
  - jadwalkan `OneTimeWorkRequest` **expedited** yang langsung `POST /sync`;
  - kirim walau tidak ada perubahan (`items: []`, `occurrences: []`).
  Tanpa ini, setiap dosis yang HP-nya kebetulan belum sync saat jendela tutup akan sampai ke
  keluarga sebagai "belum ada kabar" 10 menit kemudian, bukan MISSED
  ([sync.md §5](sync.md#5-panduan-klien-android) butir 10).
- [ ] **(baru)** HP Observer:
  - `NO_REPORT` tampil netral ("Belum ada kabar"), dengan `last_sync_at` diformat di zona Observer;
  - `LATE_REPORT` menggantikan notifikasi `NO_REPORT` dengan tag = `occurrence_id` yang sama.

### 4.3 Sync dan alarm

- [ ] WorkManager: sync periodik 4 jam + pemicu perubahan lokal, app dibuka, dan jaringan pulih.
- [ ] **(baru)** Kalau batch dipecah (unggah awal > 1000 occurrence), kirim occurrence **terbaru
      lebih dulu**.
- [ ] Tangani `409 device_inactive` dari `/sync` (jangan retry; tawarkan pindah HP).
- [ ] Alarm presisi. Di targetSdk 36, `SCHEDULE_EXACT_ALARM` **ditolak secara default** untuk
      instalasi baru:
  - cek `canScheduleExactAlarms()`;
  - kalau ditolak, pakai mode ±15 menit + banner (PRD §7);
  - catat `delivery_state` + `fired_at` **sebelum** menampilkan alarm (§14.3).
- [ ] Panduan pengecualian optimasi baterai untuk OEM yang agresif (Xiaomi, Oppo, Vivo). Tanpa
      itu, alarm dan expedited work bisa tertahan (PRD §8.6, layar Cek Kesiapan Pengingat).

### 4.4 Backup

- [ ] `android:allowBackup="true"` sudah aktif di manifest, tapi `data_extraction_rules.xml` masih
      template kosong. Putuskan secara sadar (PRD §7.4):
  - kalau tetap `true`, exclude token dan prefs terenkripsi Keystore;
  - wajibkan enkripsi lewat `disableIfNoEncryptionCapabilities="true"`.

---

## 5. Uji end-to-end di HP asli

Butuh dua HP (Patient dan Observer) setelah 4.1–4.2 selesai, backend jalan, dan relasi
keluarga aktif.

| # | Skenario | Yang harus terjadi |
|---|---|---|
| 1 | Push dasar (Lampiran A #7) | Dengan `ENABLE_DEBUG_ENDPOINTS=true`, `POST /api/v1/devices/:id/notifications` sampai ke HP |
| 2 | HP Patient online, dosis tidak ditandai | Sekitar 1–2 menit setelah jendela tutup, Observer menerima "Ibu belum menandai obat jam …" |
| 3 | Data HP Patient dimatikan setelah alarm tampil, dosis ditandai diminum, jendela tutup | ±10–12 menit setelah jendela tutup, Observer menerima "Belum ada kabar dari HP Ibu…" (**bukan** MISSED) |
| 4 | Lanjutan #3: data dinyalakan lagi | Dalam sekitar 1 menit setelah sync, Observer menerima "Kabar susulan: Ibu sudah menandai obat jam … diminum." |
| 5 | HP Patient dimatikan > 12 jam | Observer menerima "HP Ibu belum mengirim kabar lebih dari 12 jam." |

Untuk memperpendek uji, pakai `window_min` kecil (misalnya 5) pada occurrence uji.

---

## 6. PRD dan keputusan produk

- [ ] **PRD §9.4:** tambahkan bentuk diam tingkat dosis `NO_REPORT` ("belum ada kabar") dan kabar
      susulan. **§17:** ubah menjadi "kabar **pertama** ke keluarga < 15 menit". Keputusannya
      sudah dicatat di [prd-v2-audit.md](prd-v2-audit.md#4-penyimpangan-dari-teks-prd-yang-disengaja),
      tapi file PRD-nya belum diubah.
- [ ] PRD §7.4: keputusan `allowBackup` (lihat 4.4).
- [ ] Langkah berikutnya: backup terenkripsi (opsi 2, Fase 1).

---

## 7. Sebelum deploy ke server

Belum mendesak, tapi jangan sampai terlewat:

- [ ] `ADMIN_API_KEY` acak panjang; `ENABLE_DEBUG_ENDPOINTS` **tidak** diisi.
- [ ] Secret lewat environment atau secret manager: `JWT_PRIVATE_KEY`, path `FIREBASE_CREDENTIALS`,
      kredensial DB. Jangan menyalin file dari laptop ke image.
- [ ] `REDIS_HOST` diisi kalau API jalan lebih dari satu instance (rate limit bersama).
- [ ] HTTPS di depan API; atur `TrustProxy` supaya rate limit per IP membaca IP asli
      ([auth.md §8](auth.md#8-belum-dikerjakan)).
- [ ] Backup Postgres terjadwal, dan jalankan `make migrate-up` saat setiap rilis.
