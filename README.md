# App Kita — Backend

REST API untuk App Kita. Go + Fiber v3 + GORM + PostgreSQL.

Repo ini terpisah dari frontend Android (`../app_kita`) supaya bisa dikerjakan
independen (branch, CI, dan deploy sendiri).

## Struktur

```
cmd/api/            entrypoint (main.go)
internal/
  config/           koneksi DB + AutoMigrate
  model/            entitas GORM + DTO request
  repository/       akses database (interface + impl)
  service/          business logic
  handler/          HTTP request/response
  routes/           registrasi endpoint + dependency injection
docker-compose.yml  PostgreSQL + pgAdmin untuk dev lokal
```

Alur dependensi satu arah: `routes → handler → service → repository → model`.

## Menjalankan

```bash
cp .env.example .env    # sesuaikan kredensial
make db-up              # postgres :5432, pgadmin :5050
make run                # API di :8080
```

## Endpoint

| Method | Path                    | Keterangan       |
|--------|-------------------------|------------------|
| GET    | `/health`               | health check     |
| GET    | `/api/v1/templates`     | list             |
| GET    | `/api/v1/templates/:id` | detail           |
| POST   | `/api/v1/templates`     | create           |
| PUT    | `/api/v1/templates/:id` | update           |
| DELETE | `/api/v1/templates/:id` | delete (soft)    |

`templates` adalah modul contoh — copy polanya untuk entitas baru, lalu daftarkan
model di `internal/config/db.go` (AutoMigrate) dan route di `internal/routes/routes.go`.

## Menambah modul baru

1. `internal/model/<nama>.go` — struct + DTO
2. `internal/repository/<nama>_repository.go` — interface + impl
3. `internal/service/<nama>_service.go` — validasi + logic
4. `internal/handler/<nama>_handler.go` — parsing + response
5. Daftarkan di `internal/routes/routes.go` dan `AutoMigrate` di `internal/config/db.go`
