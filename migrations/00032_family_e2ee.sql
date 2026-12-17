-- +goose Up
-- E2EE Family (Zero-Knowledge untuk konten medis, metadata-aware untuk scheduling & notifikasi).
-- Semua kolom baru bersifat nullable agar 100% kompatibel dengan data dan perangkat lama.

ALTER TABLE devices
    ADD COLUMN IF NOT EXISTS key_algo TEXT,
    ADD COLUMN IF NOT EXISTS ed25519_public_key BYTEA,
    ADD COLUMN IF NOT EXISTS x25519_public_key BYTEA,
    ADD COLUMN IF NOT EXISTS x25519_public_key_sig BYTEA,
    ADD COLUMN IF NOT EXISTS keys_updated_at TIMESTAMPTZ;

ALTER TABLE shared_items
    ADD COLUMN IF NOT EXISTS key_version INT,
    ADD COLUMN IF NOT EXISTS encrypted_payload BYTEA;

ALTER TABLE control_visits
    ADD COLUMN IF NOT EXISTS key_version INT,
    ADD COLUMN IF NOT EXISTS encrypted_payload BYTEA,
    ADD COLUMN IF NOT EXISTS encrypted_notes_payload BYTEA;

CREATE TABLE IF NOT EXISTS family_link_keys (
    link_id UUID NOT NULL REFERENCES family_links(id) ON DELETE CASCADE,
    observer_device_id UUID NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    sender_device_id UUID NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    key_version INT NOT NULL CHECK (key_version >= 1),
    wrapped_fdk BYTEA NOT NULL,
    wrapped_fdk_sig BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (link_id, observer_device_id, key_version)
);

CREATE INDEX IF NOT EXISTS idx_family_link_keys_observer_device
    ON family_link_keys (observer_device_id, link_id);

-- +goose Down
DROP TABLE IF EXISTS family_link_keys;

ALTER TABLE control_visits
    DROP COLUMN IF EXISTS encrypted_notes_payload,
    DROP COLUMN IF EXISTS encrypted_payload,
    DROP COLUMN IF EXISTS key_version;

ALTER TABLE shared_items
    DROP COLUMN IF EXISTS encrypted_payload,
    DROP COLUMN IF EXISTS key_version;

ALTER TABLE devices
    DROP COLUMN IF EXISTS keys_updated_at,
    DROP COLUMN IF EXISTS x25519_public_key_sig,
    DROP COLUMN IF EXISTS x25519_public_key,
    DROP COLUMN IF EXISTS ed25519_public_key,
    DROP COLUMN IF EXISTS key_algo;
