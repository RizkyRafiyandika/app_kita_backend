# ==============================================================================
# Stage 1: Builder ("Dapur Besar" - compile Go jadi binary statis)
# ==============================================================================
FROM golang:1.26-alpine AS builder

WORKDIR /src

# Download dependency lebih dulu agar layer cache Docker tidak mengulang go mod download
# setiap kali hanya kode bisnis yang berubah.
COPY go.mod go.sum ./
RUN go mod download

# Metadata build yang disuntikkan otomatis oleh CI/Docker (--build-arg).
ARG APP_VERSION=dev
ARG GIT_COMMIT=unknown
ARG BUILT_AT=unknown

# Salin seluruh source code dan compile binary api + migrate tanpa CGO (statis & ringan).
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X app-kita/internal/buildinfo.Version=${APP_VERSION} -X app-kita/internal/buildinfo.Commit=${GIT_COMMIT} -X app-kita/internal/buildinfo.BuiltAt=${BUILT_AT}" \
    -o /out/api ./cmd/api \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate

# ==============================================================================
# Stage 2: Runtime ("Kotak Ramping" - hanya berisi binary + CA cert + migrations)
# ==============================================================================
FROM alpine:3.21

# ca-certificates wajib untuk panggilan HTTPS keluar (Firebase FCM, Resend Email).
# tzdata berjaga untuk utilitas waktu; wget sudah ada di BusyBox Alpine untuk HEALTHCHECK.
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 appkita \
 && adduser -S -u 10001 -G appkita appkita

WORKDIR /app

COPY --from=builder /out/api /app/api
COPY --from=builder /out/migrate /app/migrate
COPY --from=builder /src/migrations /app/migrations

# Jalankan sebagai non-root user (best practice keamanan container).
USER appkita

EXPOSE 8080

# Docker otomatis mengecek /readyz setiap 15 detik (memastikan Postgres siap & tidak draining).
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/readyz || exit 1

ENTRYPOINT ["/app/api"]
