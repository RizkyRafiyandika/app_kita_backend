-- Alasan pencabutan sesi kini dikirim ke klien (401 session_moved / session_password_changed /
-- token_reused), jadi nilainya dikunci CHECK supaya tidak ada ejaan liar yang jatuh ke
-- token_invalid tanpa sengaja. Kolomnya sudah ada sejak baseline (sessions.revoke_reason).
--
--   logout            POST /auth/logout
--   logout_all        POST /auth/logout-all
--   replaced          login ulang di HP yang sama menggantikan sesi lama
--   refresh_reuse     refresh token dipakai dua kali (dicuri / bocor)
--   device_mismatch   refresh datang dari device lain
--   account_deleted   DELETE /me
--   moved             akun dipindahkan ke HP lain (device_transfers)
--   password_changed  POST /auth/password mencabut sesi lain
--
-- refresh_tokens.parent_id: token mana yang dirotasi menghasilkan token ini. Dipakai grace window
-- refresh (auth.md §1.7): retry jaringan dalam 30 detik boleh mengganti anak yang belum dipakai.
--
-- +goose Up
ALTER TABLE sessions ADD CONSTRAINT chk_sessions_revoke_reason CHECK (
    revoke_reason IS NULL OR revoke_reason IN (
        'logout', 'logout_all', 'replaced', 'refresh_reuse', 'device_mismatch',
        'account_deleted', 'moved', 'password_changed'));

ALTER TABLE refresh_tokens ADD COLUMN parent_id uuid
    CONSTRAINT fk_refresh_tokens_parent REFERENCES refresh_tokens (id) ON DELETE SET NULL;
CREATE INDEX idx_refresh_tokens_parent_id ON refresh_tokens (parent_id) WHERE parent_id IS NOT NULL;

-- +goose Down
DROP INDEX idx_refresh_tokens_parent_id;
ALTER TABLE refresh_tokens DROP COLUMN parent_id;
ALTER TABLE sessions DROP CONSTRAINT chk_sessions_revoke_reason;
