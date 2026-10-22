-- deleted_at (§5.2, §12.6): hapus akun = deleted_at diisi, semua sesi dicabut, semua link jadi
-- 'revoked'; data dihapus permanen setelah 30 hari oleh scheduler.Janitor. Selama 30 hari itu
-- email tetap terpakai -- akun yang terhapus tidak bisa login, tapi masih bisa dipulihkan manual
-- oleh support (reset/ganti email memang belum ada, §22).
--
-- +goose Up
ALTER TABLE users ADD COLUMN deleted_at timestamptz;
CREATE INDEX idx_users_deleted ON users (deleted_at) WHERE deleted_at IS NOT NULL;

-- +goose Down
DROP INDEX idx_users_deleted;
ALTER TABLE users DROP COLUMN deleted_at;
