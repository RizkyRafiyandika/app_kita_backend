# Panduan Operasional & Cheat Sheet (Runbook) — App Kita

Dokumen ini memisahkan dengan jelas **kapan setiap perintah dijalankan**: mana untuk ngoding harian, mana untuk debug/tracing, mana untuk hemat baterai laptop, mana yang otomatis dijalankan CI/CD, dan mana untuk deploy production.

---

## A. Mode Dev Harian (Paling Ringan di Laptop)

Jalankan dari folder `app_kita_backend`:

```bash
# 1. Nyalakan Postgres + Redis (skip kalau sudah menyala)
make db-up

# 2. Jalankan migrasi terbaru (hanya jika ada file migrations/*.sql baru)
make migrate-up

# 3. Jalankan backend Go (otomatis terhubung Postgres + Redis + log ke terminal & logs/api.log)
make run
```

Jika ingin mengetes dari HP fisik di luar jaringan lokal (pakai terminal terpisah):
```bash
caffeinate -i ngrok http 8080
```
*(Gunakan `caffeinate -i` agar MacBook tidak sleep otomatis saat testing di HP.)*

---

## B. Mode Debug, Monitoring Grafik & Tracing `request_id`

Nyalakan **hanya saat kamu sedang debug, uji performa cache, atau demo portofolio**:

```bash
# Nyalakan Prometheus (:9090), Loki (:3100), Promtail, dan Grafana (:3000)
make monitoring-up
```

**Buka di browser:**
- **Grafana Live Dashboard:** `http://localhost:3000` (langsung terbuka ke *App Kita — Backend Live Monitoring*; login `admin`/`admin` jika ingin edit panel).
- **Prometheus Targets:** `http://localhost:9090/targets` (pastikan target `local` atau `docker` berstatus `UP`).

**Alur cepat melacak error (`request_id`):**
1. Lihat panel **Errors per Endpoint (4xx & 5xx)** di Grafana untuk tahu endpoint mana yang bermasalah.
2. Scroll ke panel **Live Error & Warning Logs** di bawahnya → salin nilai `request_id`.
3. Tempel `request_id` ke kotak **`Filter request_id`** di bagian paling atas dashboard Grafana → seluruh baris log dari request tersebut langsung tersaring.

**Perintah cepat cek kesehatan & Redis di terminal:**
```bash
# Cek readiness Postgres & Redis + latensi
curl -s http://localhost:8080/readyz | python3 -m json.tool

# Cek ringkasan cache hit-rate, DB pool, goroutine, dan RAM (JSON)
curl -s -H "X-Admin-Key: dev-admin-key" http://localhost:8080/api/v1/admin/runtime | python3 -m json.tool

# Cek metrik mentah format Prometheus
curl -s -H "X-Admin-Key: dev-admin-key" http://localhost:8080/api/v1/admin/prometheus

# Intip key yang sedang tersimpan di Redis
docker exec redis_app_kita redis-cli KEYS "appkita:*"

# Pantau perintah Redis secara real-time (Ctrl+C untuk berhenti)
docker exec -it redis_app_kita redis-cli MONITOR
```

---

## C. Hemat Baterai & Pause Sementara

Tidak ada data yang hilang — volume Postgres, Redis, dan Grafana tetap aman.

```bash
# Matikan monitoring saja (DB & Redis tetap nyala)
make monitoring-down

# Pause SEMUA container Docker (hemat baterai maksimal saat laptop dipakai kerja lain)
make stop-all

# Hentikan & hapus container + network (volume data TETAP aman; JANGAN tambah flag -v!)
make db-down
```

---

## D. Simulasi Full-Docker (Menjalankan Backend di Dalam Container)

Jika ingin menguji persis seperti lingkungan production Linux di Docker:
1. Matikan dulu `make run` lokal (`Ctrl+C`) agar port `8080` tidak bentrok.
2. Jalankan:
   ```bash
   make docker-api-up
   ```
   Urutan otomatisnya: `postgres` & `redis` healthy → `migrate up` selesai → `api` menyala dengan `HEALTHCHECK /readyz`.
3. Cek log container API:
   ```bash
   docker logs -f api_app_kita
   ```
4. Matikan kembali container API (saat mau balik ke `make run`):
   ```bash
   make docker-api-down
   ```

---

## E. CI/CD Otomatis (GitHub Actions vs Jenkins Pipeline)

Perintah testing dan build di bawah **TIDAK perlu kamu jalankan manual saat push/PR** — semuanya sudah diotomatisasi oleh GitHub Actions begitu kode di-push ke GitHub:

| Konsep di Jenkins Pipeline (Mobile) | Padanan di GitHub Actions Kita | Lokasi File |
|---|---|---|
| `Jenkinsfile` di root repo | Workflow YAML di `.github/workflows/ci.yml` | Backend: `app_kita_backend/.github/workflows/ci.yml`<br>Android: `app_kita/.github/workflows/ci.yml` |
| `triggers { pollSCM / webhook }` | `on: push / pull_request` | Otomatis jalan tiap push / buka Pull Request |
| `agent { docker ... }` | `runs-on: ubuntu-latest` + `services:` | Runner Linux gratis dari GitHub + container Postgres 16 & Redis 7 otomatis |
| `stage('Test')` | `jobs: test` | Backend: `go vet` + `go test -race ./...` (DB & Redis asli)<br>Android: `./gradlew compileDebugKotlin ... testDebugUnitTest` |
| `stage('Build & Archive')` | `jobs: docker` / `jobs: build-apk` (`needs: test`) | Backend: build image & push ke `ghcr.io` (di `main` / tag `v*`)<br>Android: `assembleDebug` & upload `.apk` artifact (di `main`) |
| `withCredentials(...)` | `secrets.GITHUB_TOKEN` | Otomatis tersedia di GitHub untuk push image ke GHCR tanpa setup token manual |

**Yang TIDAK masuk CI/CD:**
- `make run`, `ngrok`, `make monitoring-up`, `redis-cli MONITOR`, dan `curl /admin/runtime` **bukan** tugas CI/CD. Semuanya adalah alat **dev/debug lokal** atau **operasional server production**.

---

## F. Checklist Deploy ke Cloud Production (VPS / Railway / Fly.io / Cloud Run)

Saat kamu sudah siap menaruh App Kita ke server cloud sungguhan:
1. **Image Docker:** Ambil langsung image hasil CI dari `ghcr.io/<username>/<repo>:main` (atau tag rilis `v1.0.0`).
2. **Environment Variables wajib diubah dari dev:**
   - `DB_SSLMODE=require` (jika memakai Managed Postgres seperti Neon/Supabase/RDS).
   - `ADMIN_API_KEY=<string acak panjang minimal 32 karakter>`.
   - `ENABLE_DEBUG_ENDPOINTS=false` (jangan dinyalakan di production).
   - `JWT_PRIVATE_KEY` dan `FIREBASE_CREDENTIALS` disuntikkan lewat Secret Manager platform (bukan file commit di repo).
   - `LOG_FILE=` dibiarkan kosong agar log murni ke `stdout` (otomatis ditangkap platform cloud).
3. **Health Check di Platform Cloud:** Arahkan readiness/health check ke `GET /readyz`.
4. **Monitoring Gratis di Production:**
   - Pasang **UptimeRobot / Better Stack (Free Tier)** untuk ping `https://api.domainkamu.com/readyz` tiap 5 menit + notif Telegram/Email jika down.
   - Opsional: sambungkan **Grafana Cloud (Free Tier)** untuk scrape `/api/v1/admin/prometheus` dengan Bearer token `ADMIN_API_KEY`.
