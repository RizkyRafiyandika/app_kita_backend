# Panduan Operasional & Cheat Sheet (Runbook) — App Kita

Dokumen ini memisahkan dengan jelas **kapan setiap perintah dijalankan**: mana untuk ngoding harian, mana untuk debug/tracing, mana untuk hemat baterai laptop, mana yang otomatis dijalankan CI/CD, dan mana untuk deploy production.

---

## A. Mode Dev Harian (1 Perintah di Laptop)

Jalankan dari folder `app_kita_backend`:

```bash
# 1 perintah otomatis: cek Docker -> nyalakan Postgres+Redis lokal -> migrate -> jalankan API :8080
make dev
```

Terminal akan mencetak banner **`MODE : LOCAL DEV`** lengkap dengan alamat IP LAN MacBook untuk HP fisik.
Jika ingin menjalankan satu per satu secara manual, `make db-up`, `make migrate-up`, dan `make run` tetap tersedia.
Untuk melihat daftar lengkap semua shortcut (`dev` & `prod`), jalankan `make help`.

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

## F. Operasional Production Azure VPS (Rilis, Tracing & Rollback)

Panduan setup awal lengkap ada di [deploy/AZURE_SETUP.md](../deploy/AZURE_SETUP.md). Untuk rilis resmi setelah push ke `main` (dan GitHub Actions hijau):

```bash
make release-plan              # Dry-run: lihat rencana versi, changelog, & migrasi SQL baru
make release                   # Rilis resmi patch (v1.0.0 -> v1.0.1): Plan -> Approval -> Deploy sha -> Verify -> Git Tag
make release BUMP=minor        # Rilis fitur baru (v1.0.1 -> v1.1.0)
make prod-status               # Tracing live: bandingkan versi/commit Azure vs origin/main + RAM
make prod-rollback TAG=v1.0.0  # Rollback cepat ke tag lama (tag Git tidak dihapus; rilis berikutnya tetap maju)
make prod-logs                 # Pantau log live container api_app_kita di Azure
make prod-backup               # Trigger backup Postgres Azure sekarang (/opt/appkita/backups/)
make prod-db-tunnel            # Buka SSH tunnel pgAdmin/DBeaver (localhost:5433 -> Azure :5432)
make prod-rl-reset             # Reset semua key rate-limit (rl:*) di Redis Azure
make prod-sync-scripts         # Sinkronkan deploy/scripts/*.sh terbaru ke VPS tanpa menyentuh .env/secrets
make pgadmin-up / pgadmin-down # Nyalakan/matikan khusus pgAdmin lokal (:5050)
```

**Monitoring Gratis di Production:**
- Pasang **UptimeRobot / Better Stack (Free Tier)** untuk ping `https://api.rafiyandika-dev.me/readyz` tiap 5 menit + notif Telegram/Email jika down.
- Tahap 2 (saat laptop server 24 GB aktif): sambungkan **Prometheus + Grafana** + cron `rsync` off-site backup lewat **Tailscale** (lihat [deploy/AZURE_SETUP.md](../deploy/AZURE_SETUP.md)).

---

## G. Manajemen Kredensial dengan SOPS + `age`

Seluruh rahasia backend disimpan **terenkripsi di Git** pada folder `secrets/{dev,prod}/*.enc.*` menggunakan `getsops/sops` + `age`, terpisah dari konfigurasi non-secret (`config.dev.env` dan `deploy/config.prod.env`) serta state rilis (`.release.env` di VPS).

- **Lokasi private key `age` (JANGAN PERNAH commit ke Git):**
  - MacBook owner (`admin`): `~/.config/sops/age/keys.txt` *(simpan salinan backup di password manager!)*
  - Azure VPS (`prod-vps`): `/etc/sops/age/keys.txt` (`chmod 600`, hanya bisa mendekripsi `secrets/prod/*`)
- **Perintah harian:**
  ```bash
  make sops-edit-dev        # Edit secret dev (secrets/dev/app.enc.env) secara aman
  make sops-edit-prod       # Edit secret prod (secrets/prod/app.enc.env) lalu commit & deploy
  make sops-check           # Pastikan seluruh file secrets/ terenkripsi & 0 plaintext bocor
  make sops-updatekeys      # Sinkronkan penerima setelah menambah/rotasi public key di .sops.yaml
  make prod-sync-scripts    # Kirim secrets/prod/*.enc.* & script terbaru ke Azure VPS
  make prod-deploy          # Dekripsi ulang di VPS (/opt/appkita/scripts/decrypt-secrets.sh) & restart
  ```
- **Dev lokal tanpa file `.env` mentah:** `make dev`, `make run`, dan `make migrate-*` memakai `scripts/with-dev-env.sh` + `sops exec-env` untuk menyuntikkan secret langsung ke RAM proses Go. Jika ingin menjalankan simulasi container lokal (`make docker-api-up`), jalankan `make sops-dev-materialize` terlebih dahulu.
