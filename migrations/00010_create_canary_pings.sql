-- canary_pings (§8.6, §17): "alarm kenari" — satu alarm senyap/hari yang mencatat "saya berhasil
-- bangun" beserta selisih (drift) dari jadwal, merek HP, versi Android/app. Ini metrik yang
-- mengukur APLIKASINYA (keandalan alarm per merek), bukan perilaku pasien.
--
-- Dikirim klien ke POST /api/v1/canary. Diagregasi di GET /api/v1/admin/reliability untuk
-- menjawab R1 ("alarm andal di HP OEM?") dengan angka per merek.
--
-- +goose Up
CREATE TABLE canary_pings (
    id               uuid PRIMARY KEY,              -- UUIDv7 dari klien (§6.3)
    user_id          uuid NOT NULL CONSTRAINT fk_canary_user REFERENCES users (id) ON DELETE CASCADE,
    scheduled_at     timestamptz NOT NULL,          -- kapan kenari DIJADWALKAN berbunyi
    fired_at         timestamptz NOT NULL,          -- kapan benar-benar berbunyi
    drift_ms         bigint NOT NULL,               -- fired_at - scheduled_at, dalam milidetik
    manufacturer     text NOT NULL DEFAULT 'unknown',
    android_version  text NOT NULL DEFAULT 'unknown',
    app_version      text NOT NULL DEFAULT 'unknown',
    created_at       timestamptz NOT NULL DEFAULT now()
);

-- Agregasi per merek dalam rentang waktu: filter created_at, group manufacturer.
CREATE INDEX idx_canary_created ON canary_pings (created_at);
CREATE INDEX idx_canary_manufacturer ON canary_pings (manufacturer);

-- +goose Down
DROP TABLE canary_pings;
