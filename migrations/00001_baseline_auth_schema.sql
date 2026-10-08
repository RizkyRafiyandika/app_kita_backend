-- Baseline: menangkap persis skema yang sudah dibuat AutoMigrate sampai sekarang (users, devices,
-- sessions, refresh_tokens). Sengaja TIDAK memuat kolom yang baru direncanakan PRD (horizon_until,
-- manage_pin_hash, capabilities, dst) -- itu menyusul sebagai migration terpisah begitu fiturnya
-- benar-benar dikerjakan. Baseline ini cuma titik pijak: "goose up" di DB kosong wajib hasilkan
-- skema yang identik dengan yang tadinya dibuat db.AutoMigrate.
--
-- +goose Up
CREATE TABLE users (
    id            uuid PRIMARY KEY,
    email         text NOT NULL,
    password_hash text NOT NULL,
    display_name  varchar(100),
    created_at    timestamptz NOT NULL
);
CREATE UNIQUE INDEX idx_users_email ON users (email);

CREATE TABLE devices (
    id                   uuid PRIMARY KEY,
    user_id              uuid NOT NULL CONSTRAINT fk_devices_user REFERENCES users (id) ON DELETE CASCADE,
    fcm_token            text,
    app_version          varchar(32) NOT NULL,
    notif_enabled        boolean,
    exact_alarm_allowed  boolean,
    is_active            boolean NOT NULL,
    last_seen_at         timestamptz NOT NULL
);
CREATE INDEX idx_devices_user_id ON devices (user_id);
-- Tanpa unik ini, alert bisa mendarat di HP bekas yang sudah dipakai orang lain (§5.2).
CREATE UNIQUE INDEX idx_device_token ON devices (fcm_token) WHERE fcm_token IS NOT NULL;

CREATE TABLE sessions (
    id            uuid PRIMARY KEY,
    user_id       uuid NOT NULL CONSTRAINT fk_sessions_user REFERENCES users (id) ON DELETE CASCADE,
    device_id     uuid NOT NULL CONSTRAINT fk_sessions_device REFERENCES devices (id) ON DELETE CASCADE,
    created_at    timestamptz NOT NULL,
    last_used_at  timestamptz NOT NULL,
    revoked_at    timestamptz,
    revoke_reason text
);
CREATE INDEX idx_sessions_user_id ON sessions (user_id);
-- Satu instalasi aplikasi = satu akun aktif. Login ulang di HP yang sama mencabut sesi lama (§5.2).
CREATE UNIQUE INDEX idx_session_active_device ON sessions (device_id) WHERE revoked_at IS NULL;

CREATE TABLE refresh_tokens (
    id         uuid PRIMARY KEY,
    session_id uuid NOT NULL CONSTRAINT fk_refresh_tokens_session REFERENCES sessions (id) ON DELETE CASCADE,
    token_hash text NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    created_at timestamptz NOT NULL
);
CREATE INDEX idx_refresh_tokens_session_id ON refresh_tokens (session_id);
CREATE UNIQUE INDEX idx_refresh_tokens_token_hash ON refresh_tokens (token_hash);

-- +goose Down
DROP TABLE refresh_tokens;
DROP TABLE sessions;
DROP TABLE devices;
DROP TABLE users;
