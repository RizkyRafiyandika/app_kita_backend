# Autentikasi App Kita

Dokumen ini adalah bahan belajar sekaligus referensi implementasi. Bagian 1 menjelaskan
konsepnya dari nol. Bagian 2 menunjukkan penerapannya di repo ini, file demi file. Bagian 3–5
adalah kontrak API, panduan untuk service lain, dan panduan klien Android.

**Ringkasan:** pola **hybrid**, yang paling umum dipakai industri:

- **Access token = JWT** bertanda tangan EdDSA (Ed25519), berumur **15 menit**. Diverifikasi
  hanya dengan public key, **tanpa query database**. Service lain bisa memverifikasinya sendiri
  lewat `/.well-known/jwks.json`.
- **Refresh token = opaque** (string acak) yang hash-nya disimpan di PostgreSQL. Berumur 30 hari
  sejak terakhir dipakai, sekali pakai, berotasi, dan dilengkapi deteksi pemakaian ulang.
- Setiap sesi terikat ke satu `device_id`.
- Route yang mengubah data sensitif menambah **cek sesi ke DB**, supaya logout berlaku seketika
  di route itu.
- **Satu perangkat aktif per akun** (PRD §12.4): login di HP kedua berhasil, tapi HP itu baru aktif
  setelah **HP lama menyetujui** permintaan pindah (atau otomatis setelah 24 jam tanpa jawaban).
  HP lama lalu dikeluarkan dan diberi tahu alasannya.
- **Alasan pencabutan sampai ke klien**: 401 `session_moved`, `session_password_changed`,
  `token_reused`, sehingga app bisa menjelaskan kenapa harus login lagi.
- **Hapus akun** (PRD §12.6): konfirmasi password, semua sesi dan relasi dicabut, data dihapus
  permanen setelah 30 hari.

---

## Daftar isi

1. [Konsep](#1-konsep)
2. [Implementasi di repo ini](#2-implementasi-di-repo-ini)
3. [Kontrak API](#3-kontrak-api)
4. [Untuk service lain](#4-untuk-service-lain)
5. [Panduan klien Android](#5-panduan-klien-android)
6. [Kesalahan umum](#6-kesalahan-umum)
7. [Riwayat keputusan](#7-riwayat-keputusan)
8. [Belum dikerjakan](#8-belum-dikerjakan)
9. [Kesesuaian dengan PRD v2](#9-kesesuaian-dengan-prd-v2)

---

## 1. Konsep

### 1.1 Masalah yang dipecahkan

HTTP itu *stateless*: setiap request berdiri sendiri dan server tidak ingat request sebelumnya.
Jadi setiap request harus membawa bukti "saya user X".

Mengirim email + password di setiap request itu buruk: password lewat jaringan ribuan kali, dan
server harus menjalankan bcrypt (sengaja lambat, ±200 ms) di setiap request.

Solusinya: login **sekali** pakai password, server memberi **token**, lalu request berikutnya
cukup menunjukkan token itu.

### 1.2 Dua gaya token: opaque dan JWT

**Opaque token itu seperti karcis penitipan jaket.** Karcisnya hanya berisi nomor `A-417`.
Informasi "jaket biru milik Budi, rak 3" ada di buku catatan petugas. Untuk mengecek karcis,
petugas harus membuka buku. Untuk membatalkannya, cukup dicoret di buku.

**JWT itu seperti KTP.** Informasinya tertulis di kartu (nama, NIK), plus stempel yang bisa
dicek keasliannya tanpa menelepon kantor penerbitnya. Cepat dicek di mana saja, tapi kalau
dicabut, kartunya tetap terlihat sah sampai masa berlakunya habis.

| | Opaque | JWT |
|---|---|---|
| Isi token | string acak, tanpa makna | data (user, sesi, expiry) + tanda tangan |
| Verifikasi | query DB | cek tanda tangan, tanpa DB |
| Siapa yang bisa verifikasi | hanya server yang punya DB | siapa pun yang punya public key |
| Cabut sesi | seketika | harus menunggu kedaluwarsa (kecuali ada cek tambahan) |
| Yang harus dijaga | tabel sesi | private key penanda tangan |

### 1.3 Pola hybrid: ambil kelebihan keduanya

```
access token  = JWT     → sering dipakai, diverifikasi tanpa DB, umur PENDEK (15 menit)
refresh token = opaque  → jarang dipakai, dicek ke DB, bisa dicabut seketika, umur panjang
```

- Access token dipakai di setiap request, jadi dibuat cepat diverifikasi (JWT). Karena JWT tidak
  bisa dicabut, umurnya dibuat pendek.
- Refresh token hanya dipakai setiap ±15 menit, jadi boleh dicek ke DB. Karena bisa dicabut,
  ia yang memegang "nyawa" sesi.

Hasilnya: logout mematikan refresh token seketika, dan access token yang tersisa paling lama
hidup 15 menit lagi.

**Kenapa App Kita memakai pola ini:** supaya siap berkembang ke banyak service. Service baru
cukup mengambil public key dari JWKS dan bisa memverifikasi user sendiri, tanpa memanggil API
auth dan tanpa akses ke database sesi.

### 1.4 Anatomi JWT

JWT terdiri dari tiga bagian base64url yang dipisah titik: `header.payload.signature`.

```json
// header
{ "alg": "EdDSA", "typ": "at+jwt", "kid": "I1M4BpDcKi15biD4fEwjA3u907eG-wsD9OQaYXEqZ1I" }

// payload (klaim)
{
  "iss": "app-kita-api",                           // siapa penerbitnya
  "aud": ["app-kita"],                             // untuk siapa token ini
  "sub": "01a0e77c-50f4-792b-b3c1-...",            // user id
  "sid": "01a0e77c-5232-7720-b694-...",            // session id
  "did": "0192b3c4-aaaa-7000-8000-00000000000a",   // device id
  "iat": 1790589600,                               // diterbitkan (Unix time)
  "exp": 1790590500                                // kedaluwarsa (iat + 900 detik)
}
```

Hal yang wajib dipahami:

- **Base64 bukan enkripsi.** Siapa pun bisa membaca payload (coba tempel token di jwt.io). Jangan
  pernah menaruh email, nama, atau data kesehatan di dalamnya. Kita hanya menaruh ID.
- **Tanda tangan** mencegah perubahan isi. Ubah satu huruf di payload, tanda tangannya tidak
  cocok lagi dan token ditolak.
- **`typ: at+jwt`** (RFC 9068) menandai token ini sebagai access token, supaya JWT jenis lain
  yang kebetulan ditandatangani key yang sama tidak bisa menyamar jadi access token.
- **`kid`** (key id) memberi tahu verifier key mana yang dipakai. Penting saat key dirotasi dan
  ada dua key berlaku bersamaan.

**Kenapa EdDSA (asimetris), bukan HS256 (simetris):**

| | HS256 | EdDSA (Ed25519) |
|---|---|---|
| Key untuk menandatangani | secret bersama | private key (hanya API auth) |
| Key untuk memverifikasi | secret yang **sama** | public key (boleh disebar) |
| Kalau ada 5 service | secret dibagikan ke 5 service; satu bocor = semua bisa memalsukan token | 5 service hanya pegang public key; bocornya tidak berbahaya |

Untuk arsitektur multi-service, algoritma asimetris adalah satu-satunya pilihan yang masuk akal.

### 1.5 Anatomi refresh token

```go
b := make([]byte, 32)                            // 256 bit acak
rand.Read(b)                                     // crypto/rand, BUKAN math/rand
token := base64.RawURLEncoding.EncodeToString(b) // 43 karakter
```

- **Kenapa 32 byte:** ada 2^256 kemungkinan, jadi menebak token yang valid praktis mustahil.
- **Kenapa `crypto/rand`:** `math/rand` bisa diprediksi kalau seed-nya diketahui.
- **Yang disimpan hanya SHA-256-nya.** Kalau DB bocor, penyerang hanya memegang hash yang tidak
  bisa dipakai.

**Kenapa SHA-256, bukan bcrypt seperti password?**

| | Password | Refresh token |
|---|---|---|
| Dibuat oleh | manusia (`ibu1965`) | mesin, 256 bit acak |
| Bisa di-brute force? | ya | tidak |
| Hash yang dibutuhkan | lambat (bcrypt) | cepat (SHA-256) cukup |
| Dicari berdasarkan hash? | tidak (cari lewat email) | **wajib**, jadi hash harus deterministik |

bcrypt memakai salt acak, jadi `WHERE hash = ?` tidak mungkin. bcrypt sengaja lambat untuk
menutup kelemahan password buatan manusia; token acak tidak punya kelemahan itu.

### 1.6 Access vs refresh

| | Access token (JWT) | Refresh token (opaque) |
|---|---|---|
| Dikirim ke | setiap request | hanya `/auth/refresh` |
| Diverifikasi dengan | tanda tangan (tanpa DB) | lookup DB |
| Umur | 15 menit | 30 hari sejak terakhir dipakai (bergeser) |
| Dipakai | berkali-kali | **sekali**, lalu diganti (rotasi) |
| Bisa dicabut seketika? | tidak | ya |

Refresh token **bergeser**: setiap rotasi menerbitkan token baru yang berlaku 30 hari dari saat
itu. Sesi yang dipakai rutin tidak pernah kedaluwarsa. Ini disengaja: user lansia yang dipaksa
login ulang berkala akan membuat sync ke keluarga berhenti tanpa ada yang sadar.

### 1.7 Rotasi dan deteksi pemakaian ulang

Setiap refresh menandai token lama `used_at` dan menerbitkan token baru. Token lama tidak boleh
muncul lagi. Kalau muncul, berarti ada dua pihak yang memegang token yang sama.

Contoh: refresh token `R1` dicuri.

```
Kasus A — pemilik asli refresh duluan
  pemilik : kirim R1 → dapat A2 + R2          (R1 ditandai used)
  maling  : kirim R1 → R1 sudah used → REUSE → cabut sesi
  hasil   : sesi mati. Pemilik login ulang. Maling tidak dapat apa-apa.

Kasus B — maling refresh duluan
  maling  : kirim R1 → dapat A2 + R2          (R1 ditandai used)
  pemilik : kirim R1 → R1 sudah used → REUSE → cabut sesi
  hasil   : R2 maling mati seketika. A2 maling (JWT) masih hidup ≤ 15 menit,
            tapi tidak bisa diperpanjang dan ditolak di route sensitif.
```

Di kedua kasus maling kehilangan akses, paling lambat dalam 15 menit. Server tidak perlu tahu
mana yang asli: cukup tahu ada yang tidak beres, lalu mematikan sesinya.

**Grace window 30 detik (retry jaringan).** Kalau sinyal putus tepat setelah server merotasi `R1`,
app tidak pernah menerima `R2` dan mengirim `R1` lagi. Tanpa pengecualian, itu terbaca reuse dan
pengguna dipaksa login karena jaringan. Karena itu `R1` yang sudah dipakai **diterima sekali lagi**
kalau ketiganya terpenuhi:

1. dari `device_id` yang sama dengan sesinya,
2. kurang dari 30 detik sejak `R1` dipakai,
3. anak hasil rotasinya (`R2`, dicari lewat `refresh_tokens.parent_id`) **belum pernah dipakai**.

`R2` lalu dimatikan dan pasangan baru `R2'` diterbitkan, jadi tidak pernah ada dua refresh token
hidup sekaligus. Kalau `R2` ternyata dipegang pihak lain dan muncul belakangan, ia terdeteksi
sebagai reuse seperti biasa. Kalau `R2` sudah pernah dipakai, `R1` yang muncul lagi pasti salinan
→ reuse.

### 1.8 `device_id`: pengikat, bukan rahasia

`device_id` adalah UUID yang dibuat klien sekali per instalasi. Klien mengirimnya di **header
`X-Device-ID` pada setiap request** ke `/api/v1`, bukan di body, dan server menyimpannya di klaim
`did` access token.

- Tanpa header, atau header bukan UUID → 400, sebelum request sampai ke handler.
- Di route terproteksi, header harus sama dengan `did` di token → kalau beda, 401.
- Refresh dengan header device lain → ditolak **dan** sesinya dicabut.

Header dibaca sekali oleh `middleware.RequireDeviceID`, lalu handler mengambilnya lewat
`middleware.DeviceID(c)`. Modul baru yang butuh device id cukup memanggil function itu.

`device_id` dikirim klien, jadi penyerang yang ikut mencurinya bisa memalsukannya. Ini lapisan
tambahan, bukan pertahanan utama. Fungsi utamanya operasional: satu sesi aktif per HP, tahu
`fcm_token` mana yang dilepas saat logout, dan tahu HP mana yang dicabut saat "pindah HP".

### 1.9 Revoke: tiga lapis

JWT tidak bisa ditarik kembali. Karena itu pencabutan sesi bekerja dalam tiga lapis:

| Lapis | Mekanisme | Berlaku |
|---|---|---|
| 1. Refresh token | `revoked_at` dicek setiap refresh | **seketika**: sesi tidak bisa diperpanjang |
| 2. Route sensitif | `RequireActiveSession` mengecek sesi ke DB (1 lookup primary key) | **seketika** |
| 3. Route biasa | hanya tanda tangan JWT | **≤ 15 menit** (sampai `exp`) |

Route sensitif saat ini: `POST /auth/logout-all`, `POST /auth/password`, `DELETE /me`,
`POST /devices`, `POST /devices/activate`, semua route `/devices/transfer*`, `POST /sync`, semua route `/links/*`, `POST /manage-pin`, dan semua
route `/proposals*`. Route yang hanya memakai lapis 3: `POST /auth/logout`, `GET /me`, semua
route `/observed*`, dan `POST /canary`. Daftar lengkap ada di
[README.md](README.md#peta-endpoint).

Aturan praktisnya: **route yang mengubah data penting atau memicu efek ke luar** (push
notifikasi, mengubah izin keluarga, ganti password) memakai lapis 2; route yang hanya membaca
memakai lapis 3.

`GET /observed/...` sengaja hanya lapis 3, tapi revoke **Observer** tetap berlaku seketika.
Penyebabnya bukan sesi, melainkan otorisasi: setiap request mengecek `family_links` di DB
([family-link.md §1.3](family-link.md#13-kenapa-revoke-harus-seketika)).

Contoh kenapa ini penting: tanpa lapis 2, HP yang sudah logout masih bisa memanggil
`POST /devices` dengan access token lama, mendaftarkan ulang token FCM-nya, lalu menerima alert
"Ibu belum minum obat" padahal sudah logout.

**Alasan pencabutan.** `sessions.revoke_reason` dibatasi CHECK (`logout`, `logout_all`,
`replaced`, `refresh_reuse`, `device_mismatch`, `account_deleted`, `moved`, `password_changed`).
Tiga di antaranya diteruskan ke klien sebagai kode 401 khusus, baik di lapis 1 (refresh) maupun
lapis 2 (`RequireActiveSession`):

| `revoke_reason` | Kode 401 | Yang ditampilkan app |
|---|---|---|
| `moved` | `session_moved` | "Akunmu dipindahkan ke HP lain" |
| `password_changed` | `session_password_changed` | "Password diganti dari HP lain, masuk lagi" |
| `refresh_reuse` | `token_reused` | "Sesi dihentikan demi keamanan" |
| lainnya | `token_invalid` | layar login biasa |

Lapis 3 (JWT saja) tidak tahu alasan pencabutan: access token yang tersisa tetap lolos sampai
`exp`, lalu refresh-nya ditolak dengan kode di atas.

### 1.10 Siklus hidup sesi

```
LOGIN ──────► sesi baru + access A1 (JWT) + refresh R1
                │
                ├─ request pakai A1 ...           (≤ 15 menit, tanpa DB)
                │
A1 expire ───► kirim R1 ─► A2 + R2               (R1 used; A1 tetap sah sampai exp-nya)
                │
                ├─ request pakai A2 ...
                ⋮
LOGOUT / REUSE / device lain / 30 hari tidak dipakai / dipindahkan ke HP lain / hapus akun
        ─► sesi dicabut: refresh mati seketika, route sensitif menolak seketika,
           access token yang tersisa habis dalam ≤ 15 menit
```

### 1.11 Satu perangkat aktif per akun

Dua HP yang sama-sama memegang jadwal Ibu dan sama-sama berbunyi bukan bug sinkronisasi, tapi
risiko obat terminum dua kali (PRD §12.4). Karena itu setiap akun hanya punya **satu device
aktif**:

| Keadaan | Device aktif | Device lain |
|---|---|---|
| Menerima push FCM | ✅ | ❌ (kecuali satu push "akunmu dipindahkan") |
| Boleh `POST /sync` | ✅ | ❌ `409 device_inactive` |
| Dipantau CONTACT_LOST | ✅ | ❌ |
| Boleh login, baca data, layar Observer | ✅ | ✅ |
| Ganti password | ✅ | ❌ `409 transfer_required` |

HP kedua **tidak bisa mengambil alih diam-diam**. Orang yang tahu password (anak yang pernah
memasangkan app, HP lama yang dijual) tidak boleh bisa mematikan pengingat di HP Ibu tanpa
sepengetahuannya. Pindah HP wajib disetujui HP lama:

```
Login di HP A (belum ada device aktif) → HP A aktif, device_active: true, active_device: null
Login di HP B                          → sesi B sah, device_active: false,
                                         active_device: {device_name: "Samsung A14", last_seen_at}
  └─ App B: "Akunmu aktif di Samsung A14. Pindahkan ke HP ini?"
       └─ POST /devices/transfer  → transfer pending, auto_approve_at = now + 24 jam
            HP A dapat push "Izinkan pindah ke HP lain?" (device_transfer_request)
            ├─ HP A: Setujui  → POST /devices/transfer/:id/approve ─┐
            ├─ 24 jam tanpa jawaban (otomatis) ────────────────────┤
            │                                                      ▼
            │     satu transaksi: HP B is_active=true; HP A is_active=false, sesinya dicabut
            │     (moved); HP A dapat push "Akunmu dipindahkan ke HP lain" (session_revoked)
            │     → request HP A berikutnya: 401 session_moved
            ├─ HP A: Tolak    → POST /devices/transfer/:id/reject  → HP A tetap aktif
            └─ HP B: Batal    → POST /devices/transfer/:id/cancel  → tidak ada yang berubah
```

Aturan state `device_transfers` (`pending` → `completed` / `rejected` / `cancelled`):

- **Satu permintaan pending per akun** (unique index). HP yang sama menekan tombol lagi →
  permintaan yang sama dikembalikan (`200`, bukan `201`). Permintaan dari HP ketiga **menggantikan**
  yang lama (yang lama jadi `cancelled`).
- **Yang boleh bertindak:** setujui / tolak hanya HP asal (`from`), batal hanya HP tujuan (`to`).
  HP lain mendapat `404 transfer_not_found`, bukan 403, supaya id transfer tidak bisa ditebak.
- **Persetujuan otomatis 24 jam** adalah jalan keluar kalau HP lama hilang / rusak. Diselesaikan
  dua cara: **malas** (saat `GET /devices/transfer/:id`, `/incoming`, atau aksi apa pun menyentuh
  transfer yang sudah lewat batas) dan oleh **janitor** (`auto_approve_device_transfers`, tiap
  putaran janitor). Selama 24 jam itu HP lama tetap bisa menolak.
- **Tidak ada HP aktif** (HP lama sudah logout): `POST /devices/transfer` langsung `completed`
  tanpa persetujuan, `from_device: null`. Dicatat juga supaya riwayat pindah HP lengkap.
- Aksi pada transfer yang tidak lagi `pending` → `409 transfer_not_pending`.

**Data obat ikut pindah (terenkripsi ujung-ke-ujung).** Server tidak pernah memegang nama, dosis,
atau stok obat (P4), jadi server tidak bisa "mengirim" daftar obat ke HP baru. Yang dilakukan:
HP baru membuat pasangan kunci **sekali pakai** dan hanya mengirim kunci publiknya; HP lama mengunci
ekspor datanya dengan kunci itu saat menekan Izinkan; server cuma menitipkan ciphertext-nya.

Server yang dibobol tetap tidak bisa menyadap atau memalsukan paket: HP baru menampilkan **QR**
(`appkita-transfer:1:<id>:<SHA-256 kunci publik>:<PSK 32 byte>`) yang dipindai HP lama langsung dari
layar, tidak lewat server. HP lama menolak kalau sidik jari di QR tidak sama dengan `public_key` dari
server (kunci ditukar), dan PSK ikut dicampur ke kunci paket (ECDH + PSK → HKDF → AES-GCM), jadi
paket buatan server tidak bisa dibuka HP baru. Tanpa pindai, HP lama tetap bisa mengizinkan tanpa
`package`. Kedua jalur minta kunci layar HP lama dulu.

```
HP B: POST /devices/transfer {"public_key": "<base64>"}     (body boleh kosong: app versi lama)
      → transfer.public_key terlihat di GET /incoming milik HP A
HP A: POST /devices/transfer/:id/approve {"package": "<base64 ciphertext>"}
      → disimpan di device_transfer_packages dalam transaksi yang sama dengan persetujuan
      → transfer.has_package = true
HP B: GET /devices/transfer/:id/package     → {"package": "<base64>"}  (boleh diulang)
HP B: DELETE /devices/transfer/:id/package  → titipan dihapus setelah impor berhasil (idempoten)
```

- `public_key`: base64 standar, 32–200 byte setelah didekode, selain itu `400 validation_error`.
  Meminta lagi dengan kunci baru (app HP B dipasang ulang) memperbarui kunci di permintaan yang sama.
- `package`: base64 standar, maks. 2 MiB setelah didekode (`413 package_too_large`), dan harus
  berbentuk amplop `"AKT2" | uint16 panjang kunci pengirim | kunci (32–200 byte) | IV 12 | ciphertext
  + tag 16` (selain itu `400 validation_error`; server hanya memeriksa bentuk, tidak bisa membuka isi).
  Paket yang ditolak tidak memindahkan akun; transfer tetap `pending` supaya HP A bisa mencoba lagi.
- Paket hanya untuk **HP tujuan** dari transfer `completed`; HP lain `404 transfer_not_found`.
  Tidak ada paket (disetujui otomatis 24 jam, sudah di-ack, atau kedaluwarsa) → `404 package_not_found`.
- Titipan yang tidak pernah diambil dihapus janitor (`purge_device_transfer_packages`) setelah 7 hari.
- Persetujuan otomatis 24 jam **tidak** membawa data: tidak ada HP yang bisa mengunci ekspornya.

**Push ke HP lama yang sudah nonaktif.** Saat pindah selesai, HP lama sudah `is_active=false`,
padahal push normal hanya ke device aktif. Karena itu outbox punya `target_device_id`: push
dikirim ke device itu walau nonaktif. `fcm_token` HP lama sengaja belum dilepas saat pindah; outbox
worker melepasnya setelah push itu terkirim, jadi HP lama tidak menerima apa pun lagi sesudahnya
([notification.md](notification.md)).

**Nama HP.** `POST /devices` menerima `device_name` opsional (mis. `"Samsung A14"`, maks. 64
karakter) supaya dialog bisa menyebut HP mana. Tanpa nama, teks push memakai "HP lain".

Status aktif hanya diubah oleh login (device pertama), transfer yang selesai, `POST
/devices/activate` (hanya kalau **tidak ada** HP aktif lain; selain itu `409 transfer_required`),
logout, dan hapus akun. `POST /devices` tidak pernah mengaktifkan device.

### 1.12 Hapus akun

`DELETE /me` dengan konfirmasi password, dalam satu transaksi:

1. `users.deleted_at = now`. Login dengan email itu langsung ditolak (`invalid_credentials`).
2. Semua sesi dicabut (`account_deleted`), semua device dilepas, notifikasi yang belum terkirim ke
   akun itu dibuang.
3. Semua relasi `pending`/`claimed`/`active` (sebagai Patient maupun Observer) jadi `revoked`,
   proposal pending-nya batal, dan diaudit.
4. Kalau akun ini **Observer**, Patient-nya diberi tahu ("Budi tidak lagi memantau kamu karena
   akunnya dihapus"). Kalau akun ini **Patient**, Observer-nya tidak diberi tahu, sama dengan
   revoke biasa.

Setelah 30 hari, Janitor menghapus permanen user itu beserta semua datanya (`ON DELETE CASCADE`).
Selama 30 hari itu email tetap terpakai, sehingga support masih bisa memulihkan akun secara
manual.

### 1.13 Verifikasi email & lupa password (kode OTP)

Server membuat kode 6 angka, menyimpan **hash bcrypt**-nya (bukan kodenya) di `email_otps`, lalu
mengirim kodenya lewat penyedia email (Resend, paket `internal/mailer`). Dua purpose, tidak bisa
saling dipakai: `verify_email` dan `reset_password`.

| Aturan | Nilai | Alasan |
|---|---|---|
| Umur kode | 10 menit, sekali pakai | jendela serang kecil |
| Tebakan salah | 5, lalu kode hangus | 6 angka = sejuta kemungkinan |
| Minta kode | 1/menit, 5/jam per akun per purpose | spam inbox & kuota penyedia |
| Kode baru | membatalkan kode lama purpose yang sama | hanya satu kode berlaku |
| Hash | bcrypt cost 10 | DB bocor tidak bisa dibrute-force sebelum kode kedaluwarsa |

**Lupa password hanya untuk email terverifikasi** (`users.email_verified_at`). Verifikasi saat
daftar tidak wajib, tapi tanpa itu salah ketik email (`budi@gmial.com`) akan membuat kode reset
terkirim ke orang asing yang lalu bisa mengambil alih akun.

`POST /auth/password/forgot` selalu `200` dengan pesan yang sama, dan membuat + mengirim kode di
latar belakang, supaya isi maupun waktu respons tidak membocorkan email mana yang terdaftar. Begitu
juga `invalid_code` di reset: email tidak terdaftar dan kode salah tidak bisa dibedakan.

Reset password mencabut **semua** sesi (`password_reset`, klien menerimanya sebagai
`session_password_changed`), tapi status HP aktif tidak diubah: login di HP lain tetap harus lewat
pindah HP (§1.11). Tanpa itu, siapa pun yang menguasai email bisa melewati persetujuan HP lama.

Setiap pengiriman dicatat di `email_messages` (id pesan penyedia + status, tanpa alamat & isi)
untuk dicocokkan dengan webhook status pengiriman nanti.

**Pindah HP tanpa HP lama (purpose `device_transfer`).** HP lama hilang / rusak / di-reset tidak
bisa menyetujui, jadi pindah biasanya menunggu 24 jam. HP tujuan boleh meminta kode ke email akun;
kode cocok = pindah **langsung selesai** lewat `complete` yang sama dengan Izinkan (HP lama dicabut
`moved` + push), tanpa paket data (data obat hanya ada di HP lama). Keputusan produk: seketika, bukan
dipercepat, jadi siapa pun yang menguasai password **dan** email bisa mengambil alih tanpa
kesempatan HP lama menolak. Imbangannya: email akun ikut terverifikasi dan menerima pemberitahuan
"akunmu dipindahkan" (`device_moved`), sehingga pemilik asli bisa merebut kembali lewat lupa password.

---

## 2. Implementasi di repo ini

### 2.1 Peta file

| File | Tanggung jawab |
|---|---|
| [internal/authn/authn.go](../internal/authn/authn.go) | kontrak: `Principal`, `Verifier`, `Issuer`, error token |
| [internal/authn/jwt.go](../internal/authn/jwt.go) | `Signer` (terbitkan JWT) dan `JWTVerifier` (verifikasi, tanpa DB) |
| [internal/authn/keys.go](../internal/authn/keys.go) | baca/tulis key PEM, `kid` (RFC 7638), JWKS |
| [internal/config/jwt.go](../internal/config/jwt.go) | memuat private key dari env/file, server berhenti kalau tidak ada |
| [cmd/jwtkey/main.go](../cmd/jwtkey/main.go) | membuat private key baru (`make jwt-key`) |
| [internal/model/session.go](../internal/model/session.go) | tabel `sessions` + `refresh_tokens` |
| [internal/repository/auth_repository.go](../internal/repository/auth_repository.go) | query DB, transaksi, `FOR UPDATE` |
| [internal/service/auth_service.go](../internal/service/auth_service.go) | logika: validasi, bcrypt, rotasi, deteksi reuse, `CheckSession` |
| [internal/middleware/auth.go](../internal/middleware/auth.go) | `RequireAuth` (JWT) dan `RequireActiveSession` (cek DB) |
| [internal/middleware/device.go](../internal/middleware/device.go) | `RequireDeviceID`: header `X-Device-ID` wajib UUID di semua `/api/v1` |
| [internal/ratelimit/](../internal/ratelimit/) | token bucket, backend memori atau Redis ([config/ratelimit.go](../internal/config/ratelimit.go)) |
| [migrations/00001_baseline_auth_schema.sql](../migrations/00001_baseline_auth_schema.sql) | skema `users`, `devices`, `sessions`, `refresh_tokens` |
| [internal/middleware/ratelimit.go](../internal/middleware/ratelimit.go) | limit per IP dan login gagal per email |
| [internal/handler/auth_handler.go](../internal/handler/auth_handler.go) | HTTP, pemetaan error ke `code`, endpoint JWKS, `ActivateDevice`, `ChangePassword` |
| [internal/service/device_transfer_service.go](../internal/service/device_transfer_service.go), [internal/handler/device_transfer_handler.go](../internal/handler/device_transfer_handler.go), [internal/model/device_transfer.go](../internal/model/device_transfer.go) | pindah HP dengan persetujuan HP lama (§1.11) |
| [migrations/00023_session_revoke_reasons.sql](../migrations/00023_session_revoke_reasons.sql), [migrations/00024_create_device_transfers.sql](../migrations/00024_create_device_transfers.sql) | CHECK `revoke_reason`, `refresh_tokens.parent_id`, `devices.device_name`, `device_transfers`, `notification_outbox.target_device_id`, template push pindah HP |
| [internal/service/account_service.go](../internal/service/account_service.go), [internal/repository/account_repository.go](../internal/repository/account_repository.go), [internal/handler/account_handler.go](../internal/handler/account_handler.go) | hapus akun + purge 30 hari |
| [internal/scheduler/janitor.go](../internal/scheduler/janitor.go) | menjalankan purge akun dan persetujuan otomatis pindah HP berkala |
| [internal/routes/routes.go](../internal/routes/routes.go) | pemasangan route dan middleware |

`internal/authn` adalah **seam**: handler dan middleware hanya mengenal `Principal` dan
`Verifier`. Cara verifikasi bisa diganti tanpa menyentuh logika bisnis.

### 2.2 Skema database

```
users           id, email UNIQUE, password_hash, display_name, created_at, deleted_at
devices         id, user_id → users (CASCADE), fcm_token, is_active, last_seen_at,
                device_name, ...
sessions        id, user_id → users, device_id → devices,
                created_at, last_used_at, revoked_at, revoke_reason (CHECK, §1.9)
refresh_tokens  id, session_id → sessions, token_hash UNIQUE, expires_at, used_at, created_at,
                parent_id → refresh_tokens (token yang dirotasi menjadi token ini, §1.7)
device_transfers id, user_id → users, from_device_id → devices, to_device_id → devices,
                status, auto_approve_at, created_at, resolved_at
```

Access token **tidak disimpan sama sekali**. Ia membawa `sid` yang menunjuk baris `sessions`.

| Index | Kenapa |
|---|---|
| `users.email` UNIQUE | satu email satu akun (disimpan lowercase) |
| `idx_session_active_device` UNIQUE `(device_id) WHERE revoked_at IS NULL` | database sendiri menjamin satu sesi aktif per HP |
| `refresh_tokens.token_hash` UNIQUE | lookup saat refresh |
| `idx_device_transfers_one_pending` UNIQUE `(user_id) WHERE status = 'pending'` | satu permintaan pindah HP per akun |
| `idx_device_transfers_due` `(auto_approve_at) WHERE status = 'pending'` | janitor mencari yang jatuh tempo |
| semua FK `ON DELETE CASCADE` | hapus user → device, sesi, refresh token ikut terhapus |

`last_used_at` diperbarui setiap refresh (±15 menit sekali selama app dipakai), bukan setiap
request, karena request biasa tidak menyentuh DB.

Skema dibuat oleh migrasi goose
[00001_baseline_auth_schema.sql](../migrations/00001_baseline_auth_schema.sql), bukan
`AutoMigrate`. Kolom `users` dari fitur lain ditambahkan di migrasi masing-masing:
`horizon_until` dan `last_sync_at` ([sync.md](sync.md)), `manage_pin_hash` dan
`manage_pin_set_at` ([manage.md](manage.md)), dan `deleted_at`
([00017](../migrations/00017_add_users_deleted_at.sql)). Kelimanya tidak pernah ikut di respons
JSON.

### 2.3 Alur kode

**Register / Login** → `openSession` (satu transaksi):

1. `OtherActiveDevices`: kalau akun ini sudah aktif di HP lain, device ini masuk sebagai
   **nonaktif** (§1.11).
2. `AttachDevice`: upsert device, set `user_id` dan `is_active`. Baris device terkunci selama
   transaksi.
3. `RevokeDeviceSessions`: cabut sesi lama di HP itu (`replaced`).
4. Buat baris `sessions` dan `refresh_tokens` (hash).
5. `Signer.Issue`: terbitkan JWT berisi `sub`, `sid`, `did`.

**Request biasa** → `RequireAuth` → `JWTVerifier.Verify`, **tanpa DB**:

1. Ambil token dari `Authorization: Bearer ...`.
2. Parser memeriksa, berurutan: algoritma harus `EdDSA` → `typ` harus `at+jwt` → `kid` dikenal →
   tanda tangan cocok → `iss`, `aud`, `exp` (wajib ada), `iat`, dengan toleransi jam 30 detik.
3. Klaim `sub`, `sid`, `did` wajib terisi → `Principal` dipasang di context.

Urutan di langkah 2 penting: tanda tangan dicek **sebelum** kedaluwarsa, jadi token palsu yang
sudah lewat `exp` ditolak sebagai `token_invalid`, bukan `token_expired`. Kalau terbalik, klien
akan mencoba refresh untuk token yang sebenarnya palsu.

**Route sensitif** → `RequireAuth` lalu `RequireActiveSession` → `CheckSession(sid)`:
satu `SELECT` primary key, tolak kalau `revoked_at` terisi.

**Refresh** → satu transaksi:

```
hash = SHA256(refresh_token)
SELECT refresh_tokens ... FOR UPDATE      ← request paralel dengan token sama harus antre
SELECT sessions ... FOR UPDATE
  ├─ tidak ketemu               → token_invalid
  ├─ sesi sudah dicabut         → kode sesuai revoke_reason (session_moved /
  │                               session_password_changed / token_reused / token_invalid)
  ├─ used_at terisi
  │    ├─ retry jaringan (§1.7) → matikan anak yang belum dipakai, lanjut terbitkan pasangan baru
  │    └─ selain itu            → REUSE: cabut sesi → token_reused
  ├─ device_id beda             → cabut sesi → token_invalid
  ├─ kedaluwarsa                → token_invalid (sesi tidak dicabut, hanya habis)
  └─ OK: tandai used_at, buat refresh baru (parent_id = token lama), update last_used_at,
         terbitkan JWT baru
```

Saat reuse atau device lain terdeteksi, fungsi transaksi mengembalikan `nil` (commit) dan
penolakannya disimpan di variabel `denied`. Kalau error dikembalikan dari dalam transaksi, GORM
akan rollback dan pencabutan sesinya ikut batal.

**Logout** mencabut sesi (`logout`) dan melepas device (`is_active=false`, `fcm_token` dilepas).
**Logout-all** melakukannya untuk semua sesi user (`logout_all`).

**Ganti password** (`POST /auth/password`): cek password lama (bcrypt), tolak kalau HP ini bukan
HP aktif padahal ada HP aktif lain (`transfer_required`: tanpa ini, HP kedua bisa mengeluarkan HP
Ibu lewat jalan belakang), lalu dalam satu transaksi: simpan hash baru, cabut **semua sesi lain**
(`password_changed`), dan lepas device-device itu. Sesi yang mengganti tetap hidup.

**Pindah HP** (`DeviceTransferService.complete`, dalam satu transaksi): nonaktifkan HP aktif lain +
cabut sesinya (`moved`), aktifkan HP tujuan, tandai transfer `completed`, dan masukkan push
`session.moved` ke outbox dengan `target_device_id` HP lama.

### 2.4 Manajemen key

```bash
make jwt-key          # membuat jwt_private.pem (permission 0600, tidak pernah menimpa file lama)
```

Urutan sumber saat server start ([config/jwt.go](../internal/config/jwt.go)):

1. `JWT_PRIVATE_KEY`: isi PEM langsung, untuk secret di platform deploy (`\n` literal diterima).
2. `JWT_PRIVATE_KEY_FILE`: path file, default `jwt_private.pem` di root repo.

Tanpa key, server berhenti dengan pesan jelas. Sengaja tidak ada "key sementara": di multi-instance,
setiap instance akan punya key berbeda dan token dari satu instance ditolak instance lain.

- `*.pem` ada di `.gitignore`. **Jangan pernah commit private key.**
- Semua instance API harus memakai key yang **sama**.
- `kid` dihitung otomatis dari public key (RFC 7638), jadi ganti key = `kid` baru.

**Rotasi key** belum otomatis. Prosedur manual saat dibutuhkan: terbitkan dengan key baru, tetap
terima key lama di verifier selama ≥ 15 menit (umur access token), lalu buang key lama. Verifier
sudah mendukung banyak key (`map[kid]PublicKey`); yang belum ada hanya konfigurasi untuk memuat
key kedua (lihat §8).

### 2.5 Detail keamanan yang diterapkan

| Praktik | Di mana | Kenapa |
|---|---|---|
| Algoritma dikunci ke EdDSA | `NewVerifier` | menolak `alg: none` dan serangan HS256-dengan-public-key |
| `typ` wajib `at+jwt` | `keyFor` | JWT jenis lain tidak bisa menyamar jadi access token |
| `kid` wajib dikenal | `keyFor` | key yang tidak dikenal langsung ditolak |
| `iss`, `aud`, `exp` wajib | `NewVerifier` | token untuk sistem lain, atau tanpa masa berlaku, ditolak |
| Tanda tangan dicek sebelum `exp` | golang-jwt v5 | token palsu kedaluwarsa = invalid, bukan expired |
| Tidak ada PII di JWT | `Signer.Issue` | payload bisa dibaca siapa saja |
| Key file 0600, tidak pernah ditimpa | `cmd/jwtkey` | key tertimpa = semua sesi putus dan tidak bisa dipulihkan |
| Hanya hash refresh token disimpan | `hashToken` | DB bocor ≠ sesi bocor |
| bcrypt cost 12, maks. 72 byte | `NewAuthService`, `validatePassword` | tebakan mahal; bcrypt mengabaikan byte setelah ke-72 |
| Dummy bcrypt saat email tidak ada | `Login` | email terdaftar tidak bisa ditebak dari waktu respons |
| Pesan error login identik | `ErrInvalidCredentials` | tidak membocorkan email mana yang terdaftar |
| `FOR UPDATE` saat refresh | `FindRefreshTokenForUpdate` | dua refresh paralel tidak bisa sama-sama lolos |
| Commit dulu, tolak kemudian | `Refresh` (`denied`) | pencabutan karena reuse tidak ikut ter-rollback |
| Cek sesi di route sensitif | `RequireActiveSession` | logout berlaku seketika untuk aksi yang berdampak |
| `Cache-Control: no-store` di respons token | `tokenResponse` | token tidak tersimpan di cache (RFC 6749 §5.1) |
| `WWW-Authenticate: Bearer` di 401 | `middleware.Unauthorized` | sesuai RFC 6750 |
| Device orang lain → 404 | `SendToDevice` | keberadaan device orang lain tidak bocor |
| `user_id` dari token, tidak pernah dari body | handler | klien tidak bisa bertindak atas nama akun lain |
| Header `X-Device-ID` harus cocok dengan `did` | `RequireAuth` | token dari satu instalasi tidak bisa dipakai di instalasi lain |

**Jebakan Fiber v3:** handler dijalankan sesuai urutan argumen. Middleware harus di depan:

```go
auth.Post("/logout-all", requireAuth, requireActiveSession, authHandler.LogoutAll) // benar
auth.Post("/logout-all", authHandler.LogoutAll, requireAuth)                       // SALAH
```

### 2.6 Pengujian

```bash
make test
```

- **`internal/authn`**: terbit → verifikasi, kedaluwarsa + leeway, token palsu kedaluwarsa tetap
  invalid, dan penolakan untuk: `alg: none`, HS256 dengan public key, `typ` salah, key lain,
  audience/issuer lain, tanpa `sid`, payload diubah. `kid` dicocokkan dengan test vector
  RFC 8037.
- **`internal/service`**: validasi, hash, penggantian sesi per HP, rotasi, reuse, device lain,
  masa berlaku bergeser, logout (termasuk test yang mendokumentasikan bahwa JWT tetap lolos
  verifikasi tanda tangan setelah logout), logout-all, `CheckSession`, satu perangkat aktif
  (`TestLogin_OtherDeviceKeepsBothSessions`, `TestActivateDevice_RefusesWhenAnotherDeviceActive`,
  `TestLogin_ReportsActiveDevice`, `TestMe_DeviceStatus`), grace window refresh
  (`TestRefresh_NetworkRetryWithinGrace`, `TestRefresh_RetryNotAllowed`), ganti password
  (`TestChangePassword_*`), pindah HP (`device_transfer_service_test.go`: setujui, tolak, izin
  HP asal/tujuan, persetujuan otomatis malas + janitor, idempoten, permintaan baru menggantikan
  yang lama, tanpa HP aktif), dan hapus akun + purge 30 hari ke Postgres
  (`account_service_db_test.go`).
- **`internal/repository`** (Postgres): unique index satu transfer pending, `DueTransferIDs`,
  `target_device_id` di outbox, CHECK `revoke_reason`, `FindUnusedChild`
  (`auth_transfer_repository_test.go`).
- **`internal/scheduler`**: push ber-`target_device_id` sampai ke HP nonaktif lalu tokennya dilepas.
- **`internal/routes`**: urutan middleware Fiber (admin tanpa `X-Device-ID`, endpoint uji mati
  secara default).
- **`internal/middleware`**: kode error `RequireAuth` dan `RequireActiveSession` (termasuk
  `session_moved`, `session_password_changed`, `token_reused`), dan salah susun route.

**Smoke test end-to-end** ke PostgreSQL asli: 48 skenario lolos, termasuk dua refresh paralel
(satu 200, satu 401) dan **verifikasi token oleh Node.js yang hanya memakai JWKS**, sebagai
simulasi service lain.

---

## 3. Kontrak API

### 3.1 Endpoint

| Method | Path | Auth | Catatan |
|---|---|---|---|
| GET | `/.well-known/jwks.json` | – | public key untuk service lain |
| POST | `/api/v1/auth/register` | – | rate limit per IP (`registerRule`) |
| POST | `/api/v1/auth/login` | – | rate limit per IP (`loginIPRule`) + per email untuk login gagal (`loginFailRule`) |
| POST | `/api/v1/auth/refresh` | – | refresh token adalah kredensialnya; rate limit per IP (`refreshRule`) |
| POST | `/api/v1/auth/logout` | Bearer | rate limit per user (`logoutRule`) |
| POST | `/api/v1/auth/logout-all` | Bearer + sesi aktif | rate limit per user (`logoutAllRule`) |
| POST | `/api/v1/auth/password` | Bearer + sesi aktif | ganti password (§3.6); rate limit per user 5 / 15 menit |
| GET | `/api/v1/me` | Bearer | profil + status device (§3.5) |
| DELETE | `/api/v1/me` | Bearer + sesi aktif | hapus akun, body `{ "password": "..." }`; rate limit per user 5 / 15 menit |
| POST | `/api/v1/devices` | Bearer + sesi aktif | lihat [notification.md](notification.md#3-device-dan-token-fcm) |
| POST | `/api/v1/devices/activate` | Bearer + sesi aktif | aktifkan HP ini **hanya kalau tidak ada HP aktif lain**; selain itu `409 transfer_required` |
| POST | `/api/v1/devices/transfer` | Bearer + sesi aktif | HP baru minta pindah (§3.7); rate limit per user 5 / jam |
| GET | `/api/v1/devices/transfer/incoming` | Bearer + sesi aktif | HP lama: permintaan yang menunggu jawabannya |
| GET | `/api/v1/devices/transfer/:id` | Bearer + sesi aktif | status transfer (HP asal / tujuan) |
| POST | `/api/v1/devices/transfer/:id/approve` | Bearer + sesi aktif | hanya HP asal |
| POST | `/api/v1/devices/transfer/:id/reject` | Bearer + sesi aktif | hanya HP asal |
| POST | `/api/v1/devices/transfer/:id/cancel` | Bearer + sesi aktif | hanya HP tujuan |

"Sesi aktif" = lapis 2 di §1.9.

**Semua endpoint di bawah `/api/v1` wajib membawa header `X-Device-ID: <uuid>`**, kecuali
`/api/v1/admin/*`. Yang di luar `/api/v1` (`/health`, `/healthz`, `/.well-known/jwks.json`) tidak.

### 3.2 Register / Login

```http
POST /api/v1/auth/register
Content-Type: application/json
X-Device-ID: 0192b3c4-aaaa-7000-8000-00000000000a

{
  "email": "budi@example.com",
  "password": "rahasia123",
  "display_name": "Budi",
  "app_version": "1.0.0"
}
```

Login sama, tanpa `display_name`. Register membalas `201`, login `200`:

```json
{
  "status": "success",
  "message": "Akun berhasil dibuat",
  "data": {
    "token_type": "Bearer",
    "access_token": "eyJhbGciOiJFZERTQSIsImtpZCI6Ikkx...",
    "access_expires_at": "2026-09-28T10:15:00Z",
    "expires_in": 900,
    "refresh_token": "Zp81LwQe0r...",
    "refresh_expires_at": "2026-10-28T10:00:00Z",
    "user": {
      "id": "01a0e77c-...",
      "email": "budi@example.com",
      "display_name": "Budi",
      "created_at": "2026-09-28T10:00:00Z"
    },
    "device_active": true,
    "active_device": null
  }
}
```

`expires_in` adalah sisa detik yang sebenarnya, jadi bisa 899 atau 900.

`device_active: false` berarti akun ini sudah aktif di HP lain (§1.11). Login tetap berhasil, dan
`active_device` menyebut HP itu supaya app bisa bertanya "Akunmu aktif di Samsung A14. Pindahkan ke
HP ini?":

```json
"device_active": false,
"active_device": { "device_name": "Samsung A14", "last_seen_at": "2026-10-30T02:11:00Z" }
```

`active_device` terisi **tepat** saat `device_active` false; `device_name` bisa `null` kalau HP itu
belum pernah mengirimnya.

Aturan input: email valid (disimpan lowercase), password 8 karakter sampai 72 byte,
header `X-Device-ID` berisi UUID, `display_name` maksimal 100 karakter.

### 3.3 Refresh

```http
POST /api/v1/auth/refresh
X-Device-ID: 0192b3c4-aaaa-7000-8000-00000000000a

{ "refresh_token": "Zp81LwQe0r..." }
```

Membalas `200` dengan pasangan token baru (tanpa `user`). Refresh token lama langsung hangus.
Access token lama tetap sah sampai `exp`-nya, tapi klien sebaiknya langsung memakai yang baru.

Kalau respons hilang di jalan, mengirim refresh token yang sama lagi dalam **30 detik** dari HP
yang sama tetap berhasil (§1.7). Lewat dari itu = `token_reused`.

### 3.4 Kode error

Semua error berbentuk `{"status": "error", "code": "...", "message": "..."}`.

| HTTP | `code` | Arti | Yang harus dilakukan klien |
|---|---|---|---|
| 400 | `invalid_body` | body bukan JSON valid | perbaiki request |
| 400 | `validation_error` | input melanggar aturan, termasuk header `X-Device-ID` kosong / bukan UUID | tampilkan `message` |
| 401 | `invalid_credentials` | email atau password salah | tampilkan `message` |
| 401 | `token_missing` | header `Authorization` tidak ada | ke layar login |
| 401 | `token_expired` | access token habis | **refresh**, lalu ulangi request |
| 401 | `token_invalid` | token palsu, sesi dicabut (logout, diganti login baru, dll.), token milik device lain, atau refresh gagal | hapus token, ke layar login |
| 401 | `session_moved` | sesi dicabut karena akun **dipindahkan ke HP lain** (§1.11) | hapus token, hentikan pengingat lokal, tampilkan "Akunmu dipindahkan ke HP lain" |
| 401 | `session_password_changed` | sesi dicabut karena password diganti dari HP lain | hapus token, tampilkan "Password diganti, masuk lagi dengan password baru" |
| 401 | `token_reused` | refresh token dipakai dua kali (sesi dicabut) | hapus token, ke layar login, beri tahu user |
| 400 | `invalid_code` | kode OTP salah, kedaluwarsa, sudah dipakai, atau kebanyakan tebakan (§3.8) | tampilkan `message`, tawarkan "Kirim ulang kode" |
| 403 | `password_wrong` | password salah saat hapus akun atau `current_password` salah saat ganti password | tampilkan `message`; **bukan** alasan logout |
| 404 | `transfer_not_found` | transfer tidak ada / bukan milik HP ini | tutup layar transfer |
| 409 | `email_taken` | email sudah terdaftar (termasuk akun yang dihapus < 30 hari lalu) | tawarkan login |
| 409 | `device_inactive` | (`/sync`) akun ini aktif di HP lain | tawarkan "Pindahkan ke HP ini" (§3.7) |
| 409 | `transfer_required` | (`/devices/activate`, `/auth/password`) akun aktif di HP lain | minta pindah lewat `POST /devices/transfer` |
| 409 | `already_active` | (`/devices/transfer`) HP ini sudah HP aktif | anggap selesai |
| 409 | `transfer_not_pending` | setujui / tolak / batal pada transfer yang sudah selesai | muat ulang status transfer |
| 409 | `email_already_verified` | minta kode verifikasi padahal sudah terverifikasi | anggap selesai |
| 429 | `code_cooldown` | minta kode lagi < 1 menit, atau > 5 kali sejam | tampilkan hitung mundur "Kirim ulang" |
| 429 | `rate_limited` | terlalu banyak percobaan | tunggu, jangan retry otomatis |
| 500 | `internal_error` | kesalahan server | coba lagi nanti |

Hanya `token_expired` yang boleh memicu refresh. Semua 401 lainnya berarti login ulang.

`session_moved`, `session_password_changed`, dan `token_reused` dikembalikan oleh refresh **dan**
oleh route bersesi aktif (lapis 2). Klien lama yang hanya mengenal `token_invalid` tetap aman:
ketiganya juga berarti "login ulang".

### 3.5 `GET /me`

Field user tetap di level `data` seperti sebelumnya, ditambah status device:

```json
{
  "status": "success",
  "data": {
    "id": "01a0e77c-...",
    "email": "budi@example.com",
    "username": "budi",
    "display_name": "Budi",
    "created_at": "2026-09-28T10:00:00Z",
    "device_active": false,
    "active_device": { "device_name": "Samsung A14", "last_seen_at": "2026-10-30T02:11:00Z" }
  }
}
```

Aturan `active_device` sama dengan login. Dipakai app saat dibuka untuk tahu apakah HP ini masih
HP aktif tanpa menunggu push.

### 3.6 Ganti password

```http
POST /api/v1/auth/password
Authorization: Bearer ...
X-Device-ID: ...

{ "current_password": "rahasia123", "new_password": "rahasiaBaru99" }
```

`200 {"status": "success", "message": "Password diganti. HP lain yang masih masuk sudah dikeluarkan."}`.
Sesi HP ini tetap hidup; semua sesi lain dicabut (`password_changed` → 401
`session_password_changed`). Error: `400 validation_error` (`new_password` 8 karakter–72 byte),
`403 password_wrong`, `409 transfer_required` (HP ini nonaktif sementara ada HP aktif lain).

### 3.7 Pindah HP

Semua respons memakai bentuk yang sama:

```json
{
  "status": "success",
  "data": {
    "transfer": {
      "id": "01a18ae1-2ce0-70a4-a9a3-19ce43d20969",
      "status": "pending",
      "from_device": { "device_name": "Samsung A14", "last_seen_at": "2026-10-30T02:11:00Z" },
      "to_device": { "device_name": "Redmi Note 12" },
      "auto_approve_at": "2026-10-31T03:40:00Z",
      "created_at": "2026-10-30T03:40:00Z",
      "resolved_at": null
    }
  }
}
```

`status`: `pending` | `completed` | `rejected` | `cancelled`. `from_device` `null` kalau tidak
ada HP aktif saat diminta (langsung `completed`). `device_name` bisa `null`.

| Endpoint | Siapa | Respons |
|---|---|---|
| `POST /devices/transfer` (tanpa body) | HP baru (nonaktif) | `201` transfer baru (atau langsung `completed`); `200` kalau permintaan HP ini sudah ada; `409 already_active` |
| `GET /devices/transfer/:id` | HP asal / tujuan | `200` transfer; yang lewat `auto_approve_at` diselesaikan dulu |
| `GET /devices/transfer/incoming` | HP lama (aktif) | `200 {"data": {"transfer": {...} \| null}}`; bisa berstatus `completed` kalau baru saja disetujui otomatis |
| `POST /devices/transfer/:id/approve` | HP asal | `200` transfer `completed`; HP asal langsung kehilangan sesinya |
| `POST /devices/transfer/:id/reject` | HP asal | `200` transfer `rejected` |
| `POST /devices/transfer/:id/cancel` | HP tujuan | `200` transfer `cancelled` |
| `POST /devices/transfer/:id/email-code` | HP tujuan | `200`, kode ke email akun (HP lama hilang / di-reset); `429 code_cooldown` |
| `POST /devices/transfer/:id/email-confirm` | HP tujuan | `{"code"}` → `200` transfer `completed` seketika, tanpa paket; `400 invalid_code` |

Selain pemiliknya → `404 transfer_not_found`; sudah tidak `pending` → `409 transfer_not_pending`.

Push yang terlibat (data FCM, detail di [notification.md](notification.md)):

| Ke | `data.type` | Field lain | Kapan |
|---|---|---|---|
| HP lama | `device_transfer_request` | `transfer_id`, `channel: family_alert` | permintaan dibuat |
| HP lama | `session_revoked` | `reason: moved`, `channel: family_alert` | pindah selesai |

### 3.8 Verifikasi email & lupa password

Aturan & alasan di §1.13. `GET /me`, login, dan register kini berisi `user.email_verified_at`
(`null` = belum terverifikasi).

| Endpoint | Auth | Body | Hasil |
|---|---|---|---|
| `POST /auth/email/verify/request` | JWT + sesi aktif | – | `200`; `409 email_already_verified`; `429 code_cooldown` |
| `POST /auth/email/verify/confirm` | JWT + sesi aktif | `{"code"}` | `200` (idempoten); `400 invalid_code` |
| `POST /auth/password/forgot` | – | `{"email"}` | selalu `200` (kecuali format email salah) |
| `POST /auth/password/reset` | – | `{"email","code","new_password"}` | `200`, semua sesi dicabut; `400 invalid_code` |

`code` boleh berspasi (`"123 456"`); selain 6 angka → `400 validation_error`. Batas per IP: forgot
5/15 menit, reset 10/15 menit, confirm 10/15 menit per akun (`429 rate_limited`).

Konfigurasi server: `EMAIL_PROVIDER` (`resend` | `log`), `EMAIL_API_KEY`, `EMAIL_FROM`,
`EMAIL_REPLY_TO` (lihat `.env.example`). `log` tidak mengirim apa pun dan mencetak kode ke log,
hanya untuk dev.

---

## 4. Untuk service lain

Service baru (worker, dashboard, service tim lain) memverifikasi user **tanpa** memanggil API
ini dan tanpa akses ke DB sesi:

1. Ambil `GET /.well-known/jwks.json`, cache ±5 menit (`Cache-Control: public, max-age=300`).
2. Untuk setiap request, verifikasi access token:
   - `alg` harus `EdDSA`, `typ` harus `at+jwt`, `kid` harus ada di JWKS
   - tanda tangan cocok dengan public key untuk `kid` itu
   - `iss` = `app-kita-api`, `aud` berisi `app-kita`, `exp` belum lewat
3. Pakai `sub` sebagai user id. Jangan pernah percaya user id dari body.
4. Kalau `kid` tidak dikenal, ambil ulang JWKS **sekali** (mungkin key baru dirotasi), lalu tolak
   kalau tetap tidak ada.

Dari Go, verifier yang sama bisa dipakai ulang:

```go
keys := map[string]ed25519.PublicKey{jwk.Kid: pub} // dari /.well-known/jwks.json
v := authn.NewVerifier(keys, authn.Options{Issuer: "app-kita-api", Audience: "app-kita"})
p, err := v.Verify(ctx, token)
```

`internal/authn` hanya bisa diimpor dari modul ini. Kalau service baru hidup di repo lain,
pindahkan paket ini ke `pkg/authn` atau gunakan library JWT apa pun dengan aturan di atas.
Kontraknya adalah format token + JWKS, bukan kode Go.

**Batasan yang perlu diketahui service lain:** mereka hanya mendapat lapis 3 (§1.9). Untuk aksi
sensitif, service lain belum punya cara mengecek apakah sesi sudah dicabut. Kalau dibutuhkan,
tambahkan endpoint introspeksi internal (RFC 7662) (lihat §8).

---

## 5. Panduan klien Android

1. **`device_id`**: `UUID.randomUUID()` sekali saat first launch, simpan di DataStore.
2. **Penyimpanan**: refresh token terenkripsi (Android Keystore). Access token cukup di memori.
3. **Interceptor** memasang `X-Device-ID: <device_id>` di **setiap** request (termasuk
   `OkHttpClient` untuk refresh) dan `Authorization: Bearer <access_token>` di request yang butuh
   login.
4. **Authenticator** menangani 401 `token_expired`: refresh **single-flight**, lalu retry sekali.
5. **`/auth/refresh`** dipanggil lewat `OkHttpClient` terpisah tanpa Authenticator.
6. Setelah login, panggil `POST /devices` dengan token FCM, `capabilities`, dan `device_name`
   (`"${Build.MANUFACTURER} ${Build.MODEL}"`), dan ulangi setiap `onNewToken`. Jangan memanggil
   `POST /devices/activate` otomatis: di akun yang aktif di HP lain hasilnya `409 transfer_required`.
7. **`device_active: false` saat login** → tampilkan "Akunmu aktif di {active_device.device_name}
   (terakhir dipakai …). Pindahkan ke HP ini?". Ya → `POST /devices/transfer`, lalu tampilkan
   "Menunggu persetujuan dari HP lama" dengan tombol Batal (`/cancel`) dan poll
   `GET /devices/transfer/:id` (mis. tiap 5 detik selama layar terbuka, plus saat app kembali ke
   depan). `completed` → HP ini aktif, mulai sync dan jadwalkan alarm. `rejected` → "Permintaan
   ditolak dari HP lama". Selama belum aktif, jangan menjadwalkan alarm.
8. **HP lama (aktif)**: push `data.type = device_transfer_request` atau `GET
   /devices/transfer/incoming` (saat app dibuka) → tampilkan "{to_device.device_name} ingin memakai
   akunmu" dengan Setujui / Tolak dan sisa waktu sampai `auto_approve_at`.
9. **Sesi berakhir dari luar**: refresh atau route bersesi aktif membalas 401:
   - `session_moved` (atau push `data.type = session_revoked`, `reason = moved`) → hapus token,
     **hentikan semua alarm lokal**, tampilkan "Akunmu dipindahkan ke HP lain".
   - `session_password_changed` → hapus token, "Password diganti dari HP lain".
   - `token_invalid` / `token_reused` → hapus token, layar login.
   Push `session_revoked` hanya mempercepat; app tetap harus menangani 401-nya (push bisa tidak
   sampai).
10. Hapus akun: minta password, `DELETE /me`, lalu hapus semua token dan data lokal yang terkait
   akun (riwayat di Room tetap milik pengguna, tawarkan export dulu).
11. Ganti password: `POST /auth/password`; `403 password_wrong` hanya pesan di form, bukan logout.
12. **Jangan decode JWT di klien.** Waktu kedaluwarsa dibaca dari `expires_in`. Klien yang tidak
    bergantung pada isi token tidak perlu diubah kalau format token berubah.

**Kenapa single-flight wajib** (dan makin penting dengan TTL 15 menit): kalau beberapa request
paralel sama-sama mendapat `token_expired` lalu masing-masing me-refresh dengan token yang sama,
request kedua dan seterusnya terdeteksi sebagai reuse, dan user ter-logout sendiri.

Sketsa:

```kotlin
class TokenAuthenticator(
    private val store: TokenStore,
    private val refreshApi: RefreshApi, // OkHttpClient terpisah, tanpa authenticator
) : Authenticator {
    private val lock = Any()

    override fun authenticate(route: Route?, response: Response): Request? {
        if (response.priorResponse != null) return null // sudah retry sekali, menyerah
        if (!response.peekBody(512).string().contains("\"token_expired\"")) return null

        synchronized(lock) {
            val sent = response.request.header("Authorization")?.removePrefix("Bearer ")
            val current = store.accessToken
            // Request lain sudah refresh selagi kita menunggu lock: pakai token barunya.
            if (current != null && current != sent) return response.request.withBearer(current)

            val pair = refreshApi.refresh(store.refreshToken ?: return null, store.deviceId)
                ?: run { store.clear(); return null } // refresh ditolak → login ulang
            store.save(pair)
            return response.request.withBearer(pair.accessToken)
        }
    }
}
```

---

## 6. Kesalahan umum

**Khusus JWT**

1. **Tidak mengunci algoritma.** Token `alg: none` atau HS256 yang "ditandatangani" dengan public
   key akan lolos.
2. **Memakai HS256 di arsitektur multi-service.** Secret yang sama harus dibagikan ke semua
   service; satu bocor, semua bisa memalsukan token.
3. **Menaruh data pribadi di payload.** Payload hanya di-encode base64, bukan dienkripsi.
4. **Access token berumur panjang.** JWT tidak bisa dicabut; umur panjang = jendela serangan
   panjang.
5. **Mengira logout langsung mematikan JWT.** Tidak. Butuh cek sesi untuk aksi sensitif.
6. **Private key ikut ter-commit atau dibuat ulang per instance.**
7. **Klien men-decode JWT untuk logika bisnis.** Klien jadi terikat ke format token.

**Umum**

8. Menyimpan refresh token plain di DB.
9. Membuat token dari `math/rand`, timestamp, atau ID berurutan.
10. Menaruh token di URL (`?token=...`): tercatat di log, history, dan header `Referer`.
11. Request logger ikut mencatat header `Authorization`.
12. Refresh tanpa `FOR UPDATE`: race condition, deteksi reuse bolong.
13. Mengembalikan error dari dalam transaksi setelah mencabut sesi: pencabutan ikut ter-rollback.
14. Klien refresh paralel tanpa mutex: user ter-logout acak.
15. Urutan middleware Fiber terbalik: handler jalan tanpa auth.
16. Mengirim token lewat HTTP biasa. Production wajib HTTPS.

---

## 7. Riwayat keputusan

| Tanggal | Keputusan | Alasan |
|---|---|---|
| 25 Sep 2026 | Opaque token penuh (access + refresh di DB) | mengikuti PRD-v2 §13.3: revoke seketika, satu service, satu DB |
| 28 Sep 2026 | **Hybrid**: access JWT EdDSA + refresh opaque | menyiapkan arsitektur multi-service; service lain bisa verifikasi via JWKS. PRD-v2 §5.2, §12.6, §13.3 ikut direvisi |
| 30 Okt 2026 | **Pindah HP wajib disetujui HP lama**, otomatis setelah 24 jam; `POST /devices/activate` tidak lagi mengambil alih | siapa pun yang tahu password bisa mematikan pengingat di HP Ibu tanpa sepengetahuannya. Tanpa MFA: satu HP aktif + persetujuan sudah menutup risiko itu, dan 24 jam menjadi jalan keluar kalau HP lama hilang |
| 30 Okt 2026 | Alasan pencabutan dikirim ke klien (`session_moved`, `session_password_changed`, `token_reused`) | HP lama perlu menjelaskan kenapa harus login lagi dan menghentikan pengingatnya |

Yang dipertahankan dari versi opaque: seluruh mekanisme refresh token (rotasi, deteksi reuse,
pengikatan device), hash di DB, dan kontrak API ke klien. Klien Android tidak perlu berubah.

Yang dikorbankan: access token tidak bisa dicabut seketika. Ditutup dengan umur 15 menit dan
cek sesi di route sensitif.

---

## 8. Belum dikerjakan *(diperbarui 2026-12-18)*

| Item | Catatan |
|---|---|
| Rotasi key otomatis | verifier sudah mendukung banyak key; tambah config untuk memuat key lama saat rotasi |
| Endpoint introspeksi internal | agar service lain bisa mengecek sesi untuk aksi sensitif |
| Batasi bcrypt bersamaan | cegah DoS CPU lewat login massal |
| Data obat saat HP lama tidak menjawab | pindah lewat Izinkan membawa data terenkripsi (§1.11); persetujuan otomatis 24 jam tidak membawa apa pun, tinggal cadangan Auto Backup di HP |
| Webhook status email | `email_messages` sudah menyimpan id pesan Resend; tinggal endpoint webhook bertanda tangan untuk delivered/bounced/complained, dan berhenti mengirim ke alamat yang bounce |
| Domain pengirim email | sebelum domain diverifikasi di Resend (SPF/DKIM/DMARC), `onboarding@resend.dev` hanya bisa mengirim ke email pemilik akun Resend |
| `TrustProxy` non-loopback | `TrustProxy` sudah aktif untuk loopback (`cmd/api/main.go`); bila deploy di balik reverse proxy/LB non-loopback, sesuaikan daftar `Proxies` di `TrustProxyConfig` |

*(Sudah selesai: connection pool DB `SetMaxOpenConns(25)` / `SetMaxIdleConns(10)` di `internal/config/db.go`, serta janitor berkala `purge_expired_refresh_tokens` (>24 jam setelah kedaluwarsa) dan `purge_resolved_device_transfers` (>30 hari setelah selesai) di `cmd/api/main.go`.)*

---

## 9. Kesesuaian dengan PRD v2

| Aturan PRD | Status | Catatan |
|---|---|---|
| Access token JWT EdDSA 15 menit, refresh token opak 30 hari bergeser (§13.3) | ✅ | |
| Refresh token 32 byte `crypto/rand`, disimpan SHA-256, sekali pakai, reuse mencabut sesi (§13.3) | ✅ | |
| JWT hanya berisi id: `sub`, `sid`, `did` (§5.2) | ✅ | |
| Public key di `/.well-known/jwks.json` (§13.3) | ✅ | |
| bcrypt untuk password (§13.3) | ✅ | cost 12 |
| Satu sesi aktif per device, login ulang mencabut sesi lama (§5.2) | ✅ | `idx_session_active_device` |
| Pencabutan tiga lapis (§13.3) | ✅ | |
| `users`/`sessions`/`refresh_tokens` memakai UUIDv7 dari server (§6.3) | ✅ | |
| Config fail-fast tanpa DSN di kode (§13.2) | ✅ | `DB_*`, key JWT, dan Firebase wajib ada |
| Satu perangkat aktif per Patient, alur "pindahkan ke HP ini" (§12.4, §14.6) | ✅ | §1.11: disetujui HP lama atau otomatis 24 jam |
| Hapus akun: `deleted_at`, cabut sesi, link jadi `revoked`, hapus permanen 30 hari (§12.6) | ✅ | §1.12 |
| Observer menghapus akun → Patient diberi tahu (§12.6) | ✅ | |
| Reset password lewat email | ✅ | Ditarik masuk dari §22: §1.13, hanya untuk email terverifikasi |

Ringkasan untuk semua fitur ada di [prd-v2-audit.md](prd-v2-audit.md).
