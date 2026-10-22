-- last_viewed_at (§12.6): halaman "Siapa yang memantau saya" wajib menampilkan "kapan terakhir dia
-- membuka data kamu". Diisi setiap kali Observer membaca endpoint /observed/... untuk patient ini
-- (dibatasi paling sering sekali per menit supaya bacaan tidak berubah jadi tulisan per request).
--
-- +goose Up
ALTER TABLE family_links ADD COLUMN last_viewed_at timestamptz;

-- +goose Down
ALTER TABLE family_links DROP COLUMN last_viewed_at;
