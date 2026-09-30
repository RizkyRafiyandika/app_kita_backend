# Panduan Kode per Function

Referensi setiap function di repo ini, diurutkan mengikuti jalannya request: dari server start,
lalu request masuk lewat routes dan middleware, turun ke handler, service, dan paling bawah
repository / notifier / authn. Konsep auth (kenapa JWT + refresh token, kenapa hash, dan
sebagainya) dijelaskan di [auth.md](auth.md); dokumen ini fokus ke **apa yang dikerjakan setiap
function dan siapa yang memanggilnya**.

Nama function adalah link ke barisnya.

---

## Daftar isi

0. [Peta besar](#0-peta-besar)
1. [Entry point — `cmd/`](#1-entry-point--cmd)
2. [Config — `internal/config`](#2-config--internalconfig)
3. [Routes — `internal/routes`](#3-routes--internalroutes)
4. [Middleware — `internal/middleware`](#4-middleware--internalmiddleware)
5. [Handler — `internal/handler`](#5-handler--internalhandler)
6. [Service — `internal/service`](#6-service--internalservice)
7. [Authn — `internal/authn`](#7-authn--internalauthn)
8. [Repository — `internal/repository`](#8-repository--internalrepository)
9. [Notifier — `internal/notifier`](#9-notifier--internalnotifier)
10. [Model — `internal/model`](#10-model--internalmodel)
11. [Test](#11-test)

---

## 0. Peta besar

### Tanggung jawab tiap layer

```
HTTP request
  │
  ├─ routes       memasang URL → middleware → handler, dan merakit dependensi
  ├─ middleware   pemeriksaan sebelum handler: login? sesi aktif? kena rate limit?
  ├─ handler      satu-satunya yang tahu HTTP: baca body, panggil service, ubah error jadi status code
  ├─ service      logika bisnis + validasi. Tidak tahu HTTP, tidak tahu SQL
  ├─ repository   satu-satunya yang tahu SQL / GORM
  ├─ notifier     satu-satunya yang tahu FCM
  ├─ authn        satu-satunya yang tahu format token (JWT)
  └─ model        struct tabel + DTO request/response
```

Aturannya: panah dependensi hanya ke bawah. Service tidak pernah mengimpor handler, repository
tidak pernah mengimpor service. Karena itu service bisa dites dengan repository palsu tanpa DB.

### Alur utama (siapa memanggil siapa)

**Server start**

```
main
 ├─ config.ConnectDB        → getEnv, gorm.Open, AutoMigrate, buang kolom lama
 ├─ config.InitFirebase     → findInModule → messaging.Client
 ├─ notifier.NewFCM
 ├─ config.LoadJWT          → findInModule → authn.ParsePrivateKeyPEM
 ├─ routes.SetupRoutes      → authn.NewSigner, service.New*, handler.New*, middleware.*
 └─ app.Listen
```

**Login**

```
POST /api/v1/auth/login                    (header X-Device-ID)
 → middleware.RequireDeviceID                 dipasang di seluruh grup /api/v1
 → middleware.LimitByIP → middleware.LimitFailedLoginByEmail
 → AuthHandler.Login → middleware.DeviceID
    → authService.Login
       ├─ parseDeviceID, NormalizeEmail
       ├─ repo.FindUserByEmail  → bcrypt (atau dummy bcrypt kalau email tidak ada)
       └─ repo.Transaction → openSession
            ├─ repo.AttachDevice
            ├─ repo.RevokeDeviceSessions
            ├─ newToken → repo.CreateSession → repo.CreateRefreshToken(hashToken)
            └─ Signer.Issue → tokenPair
    → tokenResponse
```

**Request terproteksi biasa** (tanpa DB untuk auth)

```
GET /api/v1/me
 → middleware.RequireDeviceID
 → middleware.RequireAuth → bearerToken → JWTVerifier.Verify → keyFor → cocokkan header vs did
 → AuthHandler.Me → middleware.CurrentUser → authService.Me → repo.FindUserByID
```

**Request sensitif** (ditambah cek sesi)

```
POST /api/v1/devices
 → middleware.RequireDeviceID → middleware.RequireAuth
 → middleware.RequireActiveSession → authService.CheckSession → repo.FindSessionByID
 → DeviceHandler.Register → deviceService.Register → deviceRepo.Upsert
```

**Refresh**

```
POST /api/v1/auth/refresh → RequireDeviceID → AuthHandler.Refresh → authService.Refresh
   └─ repo.Transaction
        ├─ repo.FindRefreshTokenForUpdate(hashToken) → repo.FindSessionForUpdate
        ├─ ditolak? → repo.RevokeSession (kalau reuse / device lain) → error setelah commit
        └─ OK       → MarkRefreshTokenUsed → CreateRefreshToken → TouchSession → Signer.Issue
```

**Kirim notifikasi ke device**

```
POST /api/v1/devices/:id/notifications
 → RequireDeviceID → RequireAuth → RequireActiveSession
 → NotificationHandler.SendToDevice → notificationService.SendToDevice
     → deviceRepo.FindByID → SendToToken → fcmNotifier.Send
          └─ token mati → deviceRepo.ClearToken
 → notificationError (400 / 404 / 410 / 422 / 502)
```

---

## 1. Entry point — `cmd/`

### [`main`](../cmd/api/main.go#L13) — `cmd/api/main.go`

Merakit dan menjalankan server, berurutan:

1. `fiber.New()` membuat aplikasi HTTP.
2. `config.ConnectDB()` membuka koneksi Postgres dan migrasi tabel.
3. `config.InitFirebase()` → `notifier.NewFCM()` menyiapkan pengirim push.
4. `config.LoadJWT()` memuat private key penanda tangan access token.
5. `routes.SetupRoutes()` memasang semua endpoint.
6. `app.Listen(":" + PORT)`, default 8080.

Setiap langkah 2–4 menghentikan server (`log.Fatal`) kalau gagal. Ini disengaja (*fail-fast*):
lebih baik gagal saat start dengan pesan jelas daripada jalan setengah rusak.

### [`main`](../cmd/jwtkey/main.go#L16) — `cmd/jwtkey/main.go`

Program kecil terpisah (`make jwt-key`) untuk membuat private key Ed25519:

1. Ambil path dari argumen, default `jwt_private.pem`.
2. `ed25519.GenerateKey(crypto/rand)`.
3. `authn.EncodePrivateKeyPEM` → teks PEM.
4. Tulis dengan `O_EXCL` + permission `0600`: gagal kalau file sudah ada (key lama tidak pernah
   tertimpa), dan hanya pemilik file yang bisa membaca.
5. Cetak `kid` dari key baru.

---

## 2. Config — `internal/config`

| Function | Yang dikerjakan | Dipanggil oleh |
|---|---|---|
| [`getEnv`](../internal/config/env.go#L9) | baca env var, pakai nilai default kalau kosong | `ConnectDB`, `InitFirebase`, `LoadJWT` |
| [`findInModule`](../internal/config/env.go#L19) | cari file mulai dari working directory naik ke atas sampai folder yang berisi `go.mod`. Path absolut dicek langsung | `InitFirebase`, `LoadJWT` |
| [`ConnectDB`](../internal/config/db.go#L12) | rakit DSN dari env → `gorm.Open` dengan `TranslateError` → `AutoMigrate` semua model → buang kolom `sessions` versi lama → kembalikan `*gorm.DB` | `main` |
| [`InitFirebase`](../internal/config/firebase.go#L12) | cari `serviceAccountKey.json` (atau `FIREBASE_CREDENTIALS`) → buat Firebase App → kembalikan client FCM | `main` |
| [`LoadJWT`](../internal/config/jwt.go#L24) | ambil PEM dari `JWT_PRIVATE_KEY` (env) atau file `JWT_PRIVATE_KEY_FILE` → `authn.ParsePrivateKeyPEM` → kembalikan key + issuer + audience | `main` |

Catatan:

- **Kenapa `findInModule`:** `go run ./cmd/api` dari root repo dan "Run" dari IDE punya working
  directory berbeda. Tanpa pencarian naik ke atas, file kredensial hanya ketemu di salah satunya.
- **`TranslateError: true`** membuat pelanggaran unique index muncul sebagai
  `gorm.ErrDuplicatedKey`, sehingga service bisa mendeteksi "email sudah terdaftar" tanpa
  mengenal kode error Postgres.
- **`LoadJWT` menerima `\n` literal** di env, karena banyak platform deploy menyimpan secret
  dalam satu baris.

---

## 3. Routes — `internal/routes`

### [`SetupRoutes`](../internal/routes/routes.go#L17)

Satu-satunya tempat yang merakit dependensi (*dependency injection* manual) dan memasang URL:

1. `/health`, lalu grup `/api/v1` yang dipasangi `middleware.RequireDeviceID()`: semua route di
   dalamnya wajib membawa header `X-Device-ID`.
2. Auth: `authn.NewSigner` → `service.NewAuthService` → `handler.NewAuthHandler`, lalu membuat
   dua middleware: `requireAuth` (verifikasi JWT) dan `requireActiveSession` (cek sesi di DB).
3. `/.well-known/jwks.json` untuk service lain.
4. Grup `/auth`: register dan login dengan rate limit, refresh, logout, logout-all.
5. `/me`, grup `/devices`, dan `/api/send-notification`.

**Urutan argumen = urutan eksekusi.** `auth.Post("/logout-all", requireAuth,
requireActiveSession, authHandler.LogoutAll)` artinya cek JWT dulu, lalu cek sesi, baru
handler. Kalau handler ditaruh di depan, ia jalan tanpa pemeriksaan.

---

## 4. Middleware — `internal/middleware`

Middleware adalah function yang jalan **sebelum** handler. Ia bisa menolak request (return
error response) atau meneruskannya (`c.Next()`).

### `auth.go`

| Function | Yang dikerjakan |
|---|---|
| [`RequireAuth`](../internal/middleware/auth.go#L21) | ambil token dari header → `Verifier.Verify` (cek tanda tangan JWT, tanpa DB) → kalau ada `DeviceID(c)`, harus sama dengan `did` di token → simpan `Principal` di context request → `c.Next()` |
| [`RequireActiveSession`](../internal/middleware/auth.go#L52) | dipasang **setelah** `RequireAuth`. Ambil `SessionID` dari `Principal` → `CheckSession` ke DB → tolak kalau sesi sudah dicabut. Kalau `SessionID` kosong (route salah susun), langsung tolak tanpa query |
| [`CurrentUser`](../internal/middleware/auth.go#L68) | dipakai handler untuk membaca `Principal` yang disimpan `RequireAuth` |
| [`Unauthorized`](../internal/middleware/auth.go#L73) | balas 401 + header `WWW-Authenticate: Bearer` + JSON `{status, code, message}` |
| [`authFailure`](../internal/middleware/auth.go#L82) | ubah error jadi respons: `ErrTokenExpired` → `token_expired`, `ErrTokenInvalid` → `token_invalid`, selain itu log + 500 |
| [`bearerToken`](../internal/middleware/auth.go#L97) | pecah header `Authorization: Bearer xxx` → `xxx`. Kata "Bearer" tidak peka huruf besar/kecil; token kosong ditolak |

`SessionChecker` adalah interface kecil berisi satu method `CheckSession`. Middleware tidak
bergantung ke seluruh `AuthService`, cukup ke kemampuan yang ia butuhkan. Ini juga yang membuat
middleware mudah dites dengan stub.

`principalKey struct{}` dipakai sebagai kunci penyimpanan di context. Karena tipenya privat,
tidak ada kode lain yang bisa menimpa atau membaca nilai itu secara tidak sengaja.

### `device.go` — template metadata klien

| Function | Yang dikerjakan |
|---|---|
| [`RequireDeviceID`](../internal/middleware/device.go#L19) | baca header `X-Device-ID` → harus UUID (kalau tidak, 400 `validation_error`) → simpan dalam bentuk baku (huruf kecil) di context. Dipasang sekali di grup `/api/v1` |
| [`DeviceID`](../internal/middleware/device.go#L37) | dipakai handler mana pun untuk mengambil device id yang sudah divalidasi. Kosong kalau route tidak melewati `RequireDeviceID` |

Konstanta `HeaderXDeviceID` menyimpan nama header di satu tempat. Pola ini bisa ditiru untuk
metadata klien lain (misalnya `X-App-Version`): satu middleware yang membaca + memvalidasi, satu
function untuk mengambilnya.

### `ratelimit.go`

| Function | Yang dikerjakan |
|---|---|
| [`LimitByIP`](../internal/middleware/ratelimit.go#L19) | batasi jumlah request per IP dalam satu jendela waktu. Dipakai di register dan login |
| [`LimitFailedLoginByEmail`](../internal/middleware/ratelimit.go#L30) | batasi **percobaan gagal** per email. Email dibaca dari body lalu dinormalisasi (`NormalizeEmail`). Login sukses tidak dihitung (`SkipSuccessfulRequests`) |
| [`tooManyRequests`](../internal/middleware/ratelimit.go#L46) | balas 429 `rate_limited` |

---

## 5. Handler — `internal/handler`

Pola semua handler sama: **bind body → panggil service → ubah hasil/error jadi HTTP**. Handler
tidak berisi logika bisnis.

### `auth_handler.go`

| Function | Yang dikerjakan | Status sukses |
|---|---|---|
| [`NewAuthHandler`](../internal/handler/auth_handler.go#L19) | simpan service + JWKS | – |
| [`Register`](../internal/handler/auth_handler.go#L24) | bind `RegisterRequest` → `service.Register(DeviceID(c), ...)` | 201 + token |
| [`Login`](../internal/handler/auth_handler.go#L37) | bind `LoginRequest` → `service.Login(DeviceID(c), ...)` | 200 + token |
| [`Refresh`](../internal/handler/auth_handler.go#L51) | bind `RefreshRequest` → `service.Refresh(DeviceID(c), ...)` | 200 + token |
| [`Logout`](../internal/handler/auth_handler.go#L65) | `CurrentUser` → `service.Logout` | 200 |
| [`LogoutAll`](../internal/handler/auth_handler.go#L76) | `CurrentUser` → `service.LogoutAll` | 200 |
| [`Me`](../internal/handler/auth_handler.go#L86) | `CurrentUser` → `service.Me` | 200 + user |
| [`JWKS`](../internal/handler/auth_handler.go#L100) | kirim public key, boleh di-cache 5 menit | 200 |
| [`tokenResponse`](../internal/handler/auth_handler.go#L107) | respons sukses berisi token, dengan `Cache-Control: no-store` supaya token tidak tersimpan di cache | – |
| [`invalidBody`](../internal/handler/auth_handler.go#L116) | 400 `invalid_body` saat body bukan JSON valid | – |
| [`authError`](../internal/handler/auth_handler.go#L124) | petakan error service ke HTTP: validasi → 400, email terdaftar → 409, kredensial / token → 401 dengan `code` masing-masing. Error lain: detail ke log, klien hanya dapat pesan umum 500 | – |

### `device_handler.go`

| Function | Yang dikerjakan |
|---|---|
| [`NewDeviceHandler`](../internal/handler/device_handler.go#L16) | simpan service |
| [`Register`](../internal/handler/device_handler.go#L22) | bind `RegisterDeviceRequest` → ambil `UserID` + `DeviceID` dari **token**, bukan body → `service.Register`. Validasi gagal → 400 |

### `notification_handler.go`

| Function | Yang dikerjakan |
|---|---|
| [`NewNotificationHandler`](../internal/handler/notification_handler.go#L17) | simpan service |
| [`SendNotification`](../internal/handler/notification_handler.go#L28) | kirim ke token FCM mentah dari body (endpoint uji coba) |
| [`SendToDevice`](../internal/handler/notification_handler.go#L49) | kirim ke device `:id` milik user yang login |
| [`notificationError`](../internal/handler/notification_handler.go#L69) | input salah → 400, device tidak ada → 404, token FCM mati → 410, device belum punya token → 422, FCM gagal → 502 |

---

## 6. Service — `internal/service`

Service berisi aturan bisnis. Semua method menerima `ctx` sebagai parameter pertama, dan error
input selalu dibungkus [`ErrValidation`](../internal/service/errors.go) supaya handler cukup
mengecek satu error untuk membalas 400.

### `auth_service.go`

#### Konstruktor dan method publik

| Function | Yang dikerjakan |
|---|---|
| [`NewAuthService`](../internal/service/auth_service.go#L68) | isi default (refresh 30 hari, bcrypt cost 12, jam UTC), lalu buat **dummy bcrypt hash** untuk login dengan email yang tidak terdaftar |
| [`Register`](../internal/service/auth_service.go#L87) | validasi email / password / nama + device id (dari header, lewat parameter `rawDeviceID`) → bcrypt password → **satu transaksi**: `CreateUser` (duplikat → `ErrEmailTaken`) + `openSession` |
| [`Login`](../internal/service/auth_service.go#L137) | cari user by email. Tidak ada → tetap jalankan bcrypt ke dummy hash, lalu `ErrInvalidCredentials`. Password salah → error yang sama. Cocok → transaksi `openSession` |
| [`Refresh`](../internal/service/auth_service.go#L220) | tukar refresh token (lihat penjelasan di bawah) |
| [`Logout`](../internal/service/auth_service.go#L306) | transaksi: cabut sesi ini + lepas `fcm_token` device-nya |
| [`LogoutAll`](../internal/service/auth_service.go#L316) | transaksi: cabut semua sesi user + lepas `fcm_token` semua device-nya |
| [`Me`](../internal/service/auth_service.go#L326) | ambil profil user. User sudah terhapus → dianggap sesi tidak berlaku |
| [`CheckSession`](../internal/service/auth_service.go#L338) | cari sesi by id. Tidak ada atau sudah dicabut → `ErrTokenInvalid`. Dipakai `RequireActiveSession` |

#### [`openSession`](../internal/service/auth_service.go#L174)

Dipakai bersama oleh `Register` dan `Login`, dan selalu dijalankan di dalam transaksi:

1. `AttachDevice`: daftarkan HP, atau pindahkan kepemilikannya ke user ini.
2. `RevokeDeviceSessions`: cabut sesi lama di HP itu (alasan `replaced`). Satu HP, satu akun.
3. `newToken` → buat baris `sessions` + `refresh_tokens` (yang disimpan hanya hash-nya).
4. `issuer.Issue` → access token JWT.
5. Rakit `AuthResponse` dengan `tokenPair`.

#### [`Refresh`](../internal/service/auth_service.go#L220), langkah demi langkah

1. Validasi input: refresh token tidak kosong, device id (dari header) berupa UUID.
2. Buka transaksi. Cari refresh token dari hash-nya **dengan lock** (`FOR UPDATE`), lalu sesinya.
3. Tolak kalau: sesi sudah dicabut, token sudah pernah dipakai (**reuse** → cabut sesi), device
   berbeda (cabut sesi), atau token kedaluwarsa.
4. Kalau lolos: tandai token lama `used_at`, buat refresh token baru, perbarui `last_used_at`,
   terbitkan JWT baru.

Pola `denied`: saat menolak karena reuse atau device lain, fungsi transaksi mengembalikan `nil`
supaya pencabutan sesi **ter-commit**. Error baru dikembalikan setelah transaksi selesai. Kalau
error dikembalikan dari dalam transaksi, GORM akan rollback dan sesi yang seharusnya dicabut
malah tetap hidup.

#### Helper

| Function | Yang dikerjakan |
|---|---|
| [`tokenPair`](../internal/service/auth_service.go#L352) | rakit `TokenPair`. `expires_in` dihitung dari waktu kedaluwarsa JWT yang sebenarnya |
| [`principalOf`](../internal/service/auth_service.go#L363) | ubah baris `Session` jadi `Principal` (isi klaim JWT) |
| [`NormalizeEmail`](../internal/service/auth_service.go#L369) | huruf kecil + buang spasi. Dipakai juga oleh rate limiter supaya `Budi@X.com` dan `budi@x.com` berbagi jatah |
| [`validateEmail`](../internal/service/auth_service.go#L373) | format email valid, tanpa bentuk `Nama <email>`, maksimal 254 karakter |
| [`validatePassword`](../internal/service/auth_service.go#L383) | minimal 8 karakter, maksimal 72 byte (batas bcrypt) |
| [`parseDeviceID`](../internal/service/auth_service.go#L395) | device id harus UUID; dinormalisasi ke huruf kecil. Tetap dicek walaupun `RequireDeviceID` sudah memvalidasi: service menjaga aturannya sendiri, tidak bergantung pada pemanggil |
| [`newToken`](../internal/service/auth_service.go#L405) | refresh token: 32 byte acak `crypto/rand`, base64url |
| [`hashToken`](../internal/service/auth_service.go#L413) | SHA-256 hex, untuk disimpan dan dicari di DB |
| [`newID`](../internal/service/auth_service.go#L418) | UUIDv7 (urut waktu, bagus untuk index) |

### `device_service.go`

| Function | Yang dikerjakan |
|---|---|
| [`NewDeviceService`](../internal/service/device_service.go#L19) | simpan repository |
| [`Register`](../internal/service/device_service.go#L25) | rakit `Device` dari `userID` + `deviceID` milik sesi, versi app, izin notifikasi, dan token FCM (kosong → `NULL`) → `repo.Upsert` |
| [`appVersionOrDefault`](../internal/service/device_service.go#L46) | versi kosong → `"0.0.0"`. Dipakai juga oleh `openSession` |

### `notification_service.go`

| Function | Yang dikerjakan |
|---|---|
| [`NewNotificationService`](../internal/service/notification_service.go#L29) | simpan notifier + repository device |
| [`SendToToken`](../internal/service/notification_service.go#L33) | kirim lewat notifier. Kalau FCM bilang token mati, hapus token itu dari device mana pun supaya tidak dicoba terus |
| [`SendToDevice`](../internal/service/notification_service.go#L50) | id harus UUID → cari device → device milik user lain dianggap **tidak ada** (404, bukan 403, supaya keberadaannya tidak bocor) → belum punya token → `ErrDeviceNoToken` → `SendToToken` |

---

## 7. Authn — `internal/authn`

Paket ini satu-satunya yang tahu bentuk token. Layer lain hanya mengenal:

- [`Principal`](../internal/authn/authn.go#L20): identitas pemanggil (`UserID`, `SessionID`, `DeviceID`)
- [`Verifier`](../internal/authn/authn.go#L27): "berikan token, kembalikan Principal"
- [`Issuer`](../internal/authn/authn.go#L32): "berikan Principal, kembalikan token"

### `jwt.go`

| Function | Yang dikerjakan |
|---|---|
| [`Options.withDefaults`](../internal/authn/jwt.go#L29) | isi nilai default: umur token 15 menit, toleransi jam 30 detik, jam sistem |
| [`NewSigner`](../internal/authn/jwt.go#L56) | simpan private key + hitung `kid` dari public key-nya |
| [`Signer.Issue`](../internal/authn/jwt.go#L64) | buat klaim (`iss`, `sub`, `aud`, `iat`, `exp`, `sid`, `did`), pasang header `kid` + `typ: at+jwt`, tanda tangani dengan Ed25519 |
| [`Signer.PublicKeys`](../internal/authn/jwt.go#L90) | peta `kid → public key` untuk verifikasi |
| [`Signer.Verifier`](../internal/authn/jwt.go#L95) | verifier untuk token terbitan signer ini sendiri |
| [`Signer.JWKS`](../internal/authn/jwt.go#L99) | public key dalam format JWKS untuk endpoint publik |
| [`NewVerifier`](../internal/authn/jwt.go#L110) | siapkan parser dengan aturan ketat: algoritma wajib EdDSA, `iss` dan `aud` harus cocok, `exp` wajib ada, toleransi jam |
| [`JWTVerifier.Verify`](../internal/authn/jwt.go#L128) | parse + verifikasi token → error "expired" atau "invalid" → pastikan `sub`, `sid`, `did` terisi → `Principal` |
| [`JWTVerifier.keyFor`](../internal/authn/jwt.go#L146) | dipanggil parser untuk memilih public key: tolak kalau `typ` bukan `at+jwt` atau `kid` tidak dikenal |

### `keys.go`

| Function | Yang dikerjakan |
|---|---|
| [`publicJWK`](../internal/authn/keys.go#L29) | public key → objek JWK (`kty: OKP`, `crv: Ed25519`, `x`, `kid`) |
| [`KeyID`](../internal/authn/keys.go#L43) | `kid` = SHA-256 dari bentuk JSON baku public key (RFC 7638). Key sama → `kid` sama di semua instance |
| [`ParsePrivateKeyPEM`](../internal/authn/keys.go#L52) | teks PEM → private key Ed25519. Tolak PEM jenis lain atau key non-Ed25519 |
| [`EncodePrivateKeyPEM`](../internal/authn/keys.go#L69) | kebalikannya, dipakai `cmd/jwtkey` |

---

## 8. Repository — `internal/repository`

Satu-satunya layer yang berbicara ke database. Semua method hanya menjalankan query, tanpa
aturan bisnis.

### `auth_repository.go`

| Function | Query / efek |
|---|---|
| [`Transaction`](../internal/repository/auth_repository.go#L51) | jalankan `fn` dalam satu transaksi. Repo yang diterima `fn` terikat ke transaksi itu. `fn` mengembalikan error → rollback |
| [`CreateUser`](../internal/repository/auth_repository.go#L57) | `INSERT users` |
| [`FindUserByEmail`](../internal/repository/auth_repository.go#L61) | `SELECT users WHERE email = ?` |
| [`FindUserByID`](../internal/repository/auth_repository.go#L69) | `SELECT users WHERE id = ?` |
| [`AttachDevice`](../internal/repository/auth_repository.go#L77) | `INSERT devices ... ON CONFLICT (id) DO UPDATE` untuk `user_id`, `app_version`, `is_active`, `last_seen_at`. `fcm_token` sengaja tidak disentuh. Baris device terkunci sampai transaksi selesai |
| [`DetachDevice`](../internal/repository/auth_repository.go#L86) | `fcm_token = NULL, is_active = false` untuk satu device |
| [`DetachUserDevices`](../internal/repository/auth_repository.go#L92) | sama, untuk semua device milik user |
| [`CreateSession`](../internal/repository/auth_repository.go#L98) | `INSERT sessions` |
| [`FindSessionByID`](../internal/repository/auth_repository.go#L102) | `SELECT sessions WHERE id = ?`, tanpa lock (untuk `CheckSession`) |
| [`FindSessionForUpdate`](../internal/repository/auth_repository.go#L110) | sama, dengan `FOR UPDATE` (untuk `Refresh`) |
| [`TouchSession`](../internal/repository/auth_repository.go#L120) | `UPDATE sessions SET last_used_at` |
| [`RevokeSession`](../internal/repository/auth_repository.go#L126) / [`RevokeDeviceSessions`](../internal/repository/auth_repository.go#L130) / [`RevokeUserSessions`](../internal/repository/auth_repository.go#L134) | cabut sesi berdasarkan id / device / user. Ketiganya memanggil `revokeWhere` |
| [`revokeWhere`](../internal/repository/auth_repository.go#L140) | `UPDATE sessions SET revoked_at, revoke_reason WHERE ... AND revoked_at IS NULL`. Hanya sesi yang masih aktif, supaya alasan pencabutan pertama tidak tertimpa |
| [`CreateRefreshToken`](../internal/repository/auth_repository.go#L147) | `INSERT refresh_tokens` |
| [`FindRefreshTokenForUpdate`](../internal/repository/auth_repository.go#L151) | `SELECT refresh_tokens WHERE token_hash = ? FOR UPDATE`. Dua refresh paralel dengan token yang sama akan antre di sini |
| [`MarkRefreshTokenUsed`](../internal/repository/auth_repository.go#L163) | `UPDATE refresh_tokens SET used_at` |

### `device_repository.go`

| Function | Query / efek |
|---|---|
| [`Upsert`](../internal/repository/device_repository.go#L25) | dalam transaksi: lepas token FCM yang sama dari device lain dulu (token bisa pindah saat app diinstal ulang), lalu `INSERT ... ON CONFLICT (id) DO UPDATE` |
| [`FindByID`](../internal/repository/device_repository.go#L47) | `SELECT devices WHERE id = ?` |
| [`ClearToken`](../internal/repository/device_repository.go#L55) | `fcm_token = NULL` untuk token yang dinyatakan mati oleh FCM |

---

## 9. Notifier — `internal/notifier`

[`Notifier`](../internal/notifier/notifier.go#L25) adalah interface dengan satu method `Send`.
Service hanya mengenal interface ini, sehingga bisa dites dengan notifier palsu tanpa Firebase.

| Function | Yang dikerjakan |
|---|---|
| [`NewFCM`](../internal/notifier/fcm.go#L14) | bungkus client Firebase jadi `Notifier` |
| [`fcmNotifier.Send`](../internal/notifier/fcm.go#L18) | rakit pesan FCM (judul, isi, data, prioritas tinggi supaya tetap sampai saat HP dalam mode Doze) → kirim → terjemahkan error FCM: token tidak terdaftar / beda project → `ErrTokenGone`, format salah → `ErrInvalidArgument` |

---

## 10. Model — `internal/model`

Model tidak punya function, hanya struct. Ada dua jenis:

| Jenis | Struct | Keterangan |
|---|---|---|
| Tabel | [`User`](../internal/model/user.go), [`Device`](../internal/model/device.go), [`Session`, `RefreshToken`](../internal/model/session.go) | tag `gorm:"..."` menentukan kolom, index, dan foreign key. Field pointer (`*User`, `*Device`) hanya untuk membuat foreign key `ON DELETE CASCADE`, tidak pernah diisi |
| DTO | [`RegisterRequest`, `LoginRequest`, `RefreshRequest`, `TokenPair`, `AuthResponse`](../internal/model/auth.go), `RegisterDeviceRequest`, `SendDeviceNotificationRequest` | bentuk JSON request dan response. `json:"-"` (misalnya `PasswordHash`) berarti field itu tidak pernah dikirim ke klien |

Konstanta `Revoke*` di [session.go](../internal/model/session.go) adalah nilai yang boleh mengisi
`sessions.revoke_reason`.

---

## 11. Test

```bash
make test
```

| File | Menguji | Teknik |
|---|---|---|
| [authn/jwt_test.go](../internal/authn/jwt_test.go) | terbit + verifikasi JWT, kedaluwarsa, 10 jenis token yang wajib ditolak, test vector RFC 8037 | key Ed25519 asli yang dibuat per test |
| [service/auth_service_test.go](../internal/service/auth_service_test.go) | register, login, rotasi, reuse, logout, `CheckSession` | `fakeAuthRepo` (map di memori) + `fakeClock` (jam palsu, jadi "30 hari kemudian" bisa dites dalam milidetik) |
| [service/notification_service_test.go](../internal/service/notification_service_test.go) | kirim notifikasi, token mati dihapus, device milik orang lain | `fakeNotifier` + `fakeDeviceRepo` |
| [middleware/auth_test.go](../internal/middleware/auth_test.go) | kode error `RequireAuth` dan `RequireActiveSession`, header device vs token | `stubVerifier` + `stubChecker`, request lewat `app.Test` |
| [middleware/device_test.go](../internal/middleware/device_test.go) | header wajib, harus UUID, dinormalisasi | request lewat `app.Test` |

Semua test berjalan tanpa database dan tanpa Firebase, karena setiap layer hanya bergantung
pada interface dari layer di bawahnya.
