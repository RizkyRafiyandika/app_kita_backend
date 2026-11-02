-- priority (§5.2): seberapa penting obat ini menurut Patient. Bukan data medis (P4) -- hanya tingkat
-- pengingat yang dipilih di app. Server memakainya untuk memilih varian template ("<key>.urgent")
-- dan channel Android yang lebih keras (family_alert_urgent) saat mengabari keluarga.
--
-- +goose Up
ALTER TABLE shared_items ADD COLUMN priority text NOT NULL DEFAULT 'NORMAL'
    CHECK (priority IN ('NORMAL', 'IMPORTANT', 'URGENT'));

-- +goose Down
ALTER TABLE shared_items DROP COLUMN priority;
