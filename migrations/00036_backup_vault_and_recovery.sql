-- +goose Up
-- Tahap 2: Cadangan otomatis terenkripsi (Zero-Knowledge E2EE Vault) + Kontak Pemulihan Keluarga
-- (HPKE X25519 + Ed25519). Server hanya menyimpan ciphertext & kunci terbungkus, tidak pernah
-- melihat plaintext obat/kontrol maupun raw backup key.

CREATE TABLE IF NOT EXISTS user_backup_vaults (
    user_id           uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    format_version    int NOT NULL DEFAULT 1,
    key_version       int NOT NULL DEFAULT 1,
    encrypted_payload bytea NOT NULL,
    item_count        int NOT NULL DEFAULT 0,
    control_count     int NOT NULL DEFAULT 0,
    source_device_id  uuid REFERENCES devices(id) ON DELETE SET NULL,
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS backup_recovery_guardians (
    link_id                uuid NOT NULL REFERENCES family_links(id) ON DELETE CASCADE,
    observer_device_id     uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    key_version            int NOT NULL,
    sender_device_id       uuid REFERENCES devices(id) ON DELETE SET NULL,
    wrapped_backup_key     bytea NOT NULL,
    wrapped_backup_key_sig bytea NOT NULL,
    updated_at             timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (link_id, observer_device_id, key_version)
);

CREATE INDEX IF NOT EXISTS idx_backup_guardians_link
    ON backup_recovery_guardians (link_id, key_version DESC);

CREATE TABLE IF NOT EXISTS backup_recovery_requests (
    id                       uuid PRIMARY KEY,
    user_id                  uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    requester_device_id      uuid NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    link_id                  uuid NOT NULL REFERENCES family_links(id) ON DELETE CASCADE,
    guardian_user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key_version              int NOT NULL,
    status                   text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'expired')),
    rewrapped_backup_key     bytea,
    rewrapped_backup_key_sig bytea,
    guardian_device_id       uuid REFERENCES devices(id) ON DELETE SET NULL,
    expires_at               timestamptz NOT NULL,
    created_at               timestamptz NOT NULL DEFAULT now(),
    resolved_at              timestamptz
);

CREATE INDEX IF NOT EXISTS idx_backup_recovery_guardian_pending
    ON backup_recovery_requests (guardian_user_id, status, expires_at);

CREATE INDEX IF NOT EXISTS idx_backup_recovery_user_device
    ON backup_recovery_requests (user_id, requester_device_id, created_at DESC);

-- Template notifikasi pemulihan cadangan lewat keluarga (selaras fallback_templates.go).
INSERT INTO notification_templates (key, channel, audience, title, body, dialog_mode, dialog_badge, dialog_tone, dialog_icon, dialog_action)
VALUES
    ('backup.recovery_request', 'push', 'observer',
     '{{patient_name}} minta bantu pulihkan data obat',
     '{{patient_name}} berpindah ke HP baru dan butuh bantuanmu membuka cadangan terenkripsi. Ketuk untuk membantu.',
     'info', 'Bantu pulihkan', 'warning', 'group', 'Buka Keluarga'),
    ('backup.recovery_approved', 'push', 'patient',
     '{{guardian_name}} menyetujui pemulihan data',
     'Cadangan obat & jadwal kontrolmu siap dipulihkan otomatis di HP ini.',
     'info', 'Pemulihan siap', 'success', 'check', 'Buka Beranda')
ON CONFLICT (key, locale) DO NOTHING;

-- +goose Down
DELETE FROM notification_templates
WHERE key IN ('backup.recovery_request', 'backup.recovery_approved');

DROP TABLE IF EXISTS backup_recovery_requests;
DROP TABLE IF EXISTS backup_recovery_guardians;
DROP TABLE IF EXISTS user_backup_vaults;
