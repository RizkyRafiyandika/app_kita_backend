-- occurrences (§5.2/§6.1). PENYIMPANGAN TERDOKUMENTASI dari DDL literal di PRD-v2.md §5.2:
--
-- 1. `status` BUKAN kolom `GENERATED ALWAYS AS (...) STORED`. Dites langsung ke Postgres 16:
--    ekspresi itu pakai now(), dan now() itu STABLE bukan IMMUTABLE -- Postgres menolak dengan
--    "ERROR: generation expression is not immutable". Bahkan kalau diizinkan, STORED cuma
--    dihitung ulang saat baris di-INSERT/UPDATE, bukan terus mengikuti jam jalan -- dosis yang
--    PENDING akan nyangkut PENDING selamanya kecuali ada yang menulis ulang barisnya. Diganti
--    fungsi SQL STABLE (occurrence_status, di bawah), dipanggil tiap baca -- konsisten dengan
--    §7.3 yang sudah menyatakan prinsip ini untuk klien: "status diturunkan saat dibaca".
-- 2. `idx_occ_sweep` DI PRD nunjuk ke `WHERE outcome='NONE' AND status='PENDING'` -- selain
--    'status' sekarang bukan kolom, kondisinya juga terbalik dari kebutuhan sweeper (§12.5):
--    sweeper cari baris yang SUDAH lewat jatuh tempo (due_at+window_min < now()), bukan yang
--    masih PENDING. Diganti `WHERE outcome = 'NONE'`, cocok dengan query sweeper yang sebenarnya.
--
-- +goose Up
CREATE TABLE occurrences (
    id              uuid PRIMARY KEY,
    patient_id      uuid NOT NULL CONSTRAINT fk_occurrences_patient REFERENCES users (id) ON DELETE CASCADE,
    item_id         uuid NOT NULL,              -- OPAK, sama seperti shared_items.id. Tanpa FK, sengaja (§5.2).
    due_at          timestamptz NOT NULL,
    window_min      int NOT NULL DEFAULT 120,
    local_label     text NOT NULL,
    local_date      date NOT NULL,
    delivery_state  text NOT NULL DEFAULT 'UNKNOWN'
        CHECK (delivery_state IN ('UNKNOWN', 'SHOWN', 'SUPPRESSED')),
    fired_at        timestamptz,
    outcome         text NOT NULL DEFAULT 'NONE'
        CHECK (outcome IN ('NONE', 'TAKEN', 'SKIPPED', 'SNOOZED')),
    acted_at        timestamptz,
    notify_observer boolean NOT NULL DEFAULT true,
    origin_device   uuid NOT NULL CONSTRAINT fk_occurrences_device REFERENCES devices (id),
    client_rev      bigint NOT NULL DEFAULT 0,
    UNIQUE (patient_id, item_id, due_at)        -- kunci idempotensi sync (§14.9), gratis
);

-- Partial index buat sweeper (§12.5): menyusut seiring dosis ditandai (outcome bergerak dari NONE).
CREATE INDEX idx_occ_sweep ON occurrences (due_at) WHERE outcome = 'NONE';

-- Satu-satunya tempat logika "status" ditulis (P5). Dipanggil tiap baca (handler Observer,
-- sweeper, export) -- TIDAK PERNAH disimpan di kolom, supaya otomatis ikut jam jalan tanpa
-- perlu ada yang menulis ulang baris.
CREATE FUNCTION occurrence_status(outcome text, delivery_state text, due_at timestamptz, window_min int)
RETURNS text
LANGUAGE sql STABLE AS $$
    SELECT CASE
        WHEN outcome = 'TAKEN'   THEN 'TAKEN'
        WHEN outcome = 'SKIPPED' THEN 'SKIPPED'
        WHEN now() < due_at + (window_min || ' minutes')::interval THEN 'PENDING'
        WHEN delivery_state = 'SHOWN' THEN 'MISSED'
        ELSE 'UNREMINDED'
    END
$$;

-- +goose Down
DROP FUNCTION occurrence_status(text, text, timestamptz, int);
DROP TABLE occurrences;
