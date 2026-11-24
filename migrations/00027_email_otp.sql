-- Verifikasi email & lupa password lewat kode OTP yang dikirim via email (auth.md §1.13).
--
-- users.email_verified_at: NULL = email belum pernah dibuktikan milik pengguna. Lupa password hanya
-- untuk email terverifikasi, supaya salah ketik email saat daftar tidak membuat kode reset terkirim
-- ke orang asing.
--
-- email_otps: hanya HASH kode (bcrypt), tidak pernah kodenya. Satu kode berlaku 10 menit, maksimal 5
-- tebakan, sekali pakai. Meminta kode baru membatalkan kode lama dengan purpose yang sama.
--
-- email_messages: jejak pengiriman (id pesan dari penyedia + status) untuk dicocokkan dengan webhook.
-- Alamat email, isi email, dan kode TIDAK disimpan di sini.
--
-- +goose Up
ALTER TABLE users ADD COLUMN email_verified_at timestamptz;

CREATE TABLE email_otps (
    id          uuid        PRIMARY KEY,
    user_id     uuid        NOT NULL CONSTRAINT fk_email_otps_user REFERENCES users (id) ON DELETE CASCADE,
    purpose     text        NOT NULL CONSTRAINT chk_email_otps_purpose CHECK (purpose IN ('verify_email', 'reset_password')),
    code_hash   text        NOT NULL,
    attempts    integer     NOT NULL DEFAULT 0,
    expires_at  timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_email_otps_user_purpose ON email_otps (user_id, purpose, created_at DESC);
CREATE INDEX idx_email_otps_created ON email_otps (created_at);

CREATE TABLE email_messages (
    id                  uuid        PRIMARY KEY,
    user_id             uuid        CONSTRAINT fk_email_messages_user REFERENCES users (id) ON DELETE SET NULL,
    purpose             text        NOT NULL,
    provider            text        NOT NULL,
    provider_message_id text,
    status              text        NOT NULL CONSTRAINT chk_email_messages_status
                                    CHECK (status IN ('sent', 'failed', 'delivered', 'bounced', 'complained')),
    error               text,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX uq_email_messages_provider_id ON email_messages (provider_message_id)
    WHERE provider_message_id IS NOT NULL;

-- Reset password mencabut semua sesi dengan alasan sendiri (klien menerimanya sebagai
-- session_password_changed, sama seperti ganti password).
ALTER TABLE sessions DROP CONSTRAINT chk_sessions_revoke_reason;
ALTER TABLE sessions ADD CONSTRAINT chk_sessions_revoke_reason CHECK (
    revoke_reason IS NULL OR revoke_reason IN (
        'logout', 'logout_all', 'replaced', 'refresh_reuse', 'device_mismatch',
        'account_deleted', 'moved', 'password_changed', 'password_reset'));

-- +goose Down
ALTER TABLE sessions DROP CONSTRAINT chk_sessions_revoke_reason;
ALTER TABLE sessions ADD CONSTRAINT chk_sessions_revoke_reason CHECK (
    revoke_reason IS NULL OR revoke_reason IN (
        'logout', 'logout_all', 'replaced', 'refresh_reuse', 'device_mismatch',
        'account_deleted', 'moved', 'password_changed'));
DROP TABLE email_messages;
DROP TABLE email_otps;
ALTER TABLE users DROP COLUMN email_verified_at;
