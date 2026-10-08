-- horizon_until (§5.2, §9.4): "sampai kapan klien sudah menaikkan jadwal". Sweeper pakai ini
-- supaya tidak menyimpulkan "tidak ada jadwal" padahal yang benar "server belum tau jadwalnya".
-- Sengaja ditunda dari baseline (00001) sampai fiturnya (sweeper) benar-benar dikerjakan.
--
-- +goose Up
ALTER TABLE users ADD COLUMN horizon_until timestamptz;

-- +goose Down
ALTER TABLE users DROP COLUMN horizon_until;
