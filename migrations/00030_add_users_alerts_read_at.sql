-- Simpan waktu terakhir pengguna menandai lonceng notifikasi sebagai sudah dibaca agar status
-- baca tidak hilang saat aplikasi ditutup atau dibuka di perangkat lain.
-- +goose Up
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS alerts_read_at timestamptz;

-- +goose Down
ALTER TABLE users
    DROP COLUMN IF EXISTS alerts_read_at;
