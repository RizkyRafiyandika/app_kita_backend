-- Kenari yang TIDAK berbunyi (§8.6, §17). Sebelumnya fired_at wajib NOT NULL, jadi kenari yang
-- gagal bunyi tidak pernah tercatat dan persentase "tepat waktu" hanya dihitung dari kenari yang
-- berhasil -- keandalan per merek terlihat lebih tinggi dari kenyataan. Sekarang klien melaporkan
-- kenari yang terlewat dengan fired_at = NULL, dan agregasi menghitungnya sebagai gagal.
--
-- Agregasi juga pindah dari created_at (waktu diterima server) ke scheduled_at (waktu kenari
-- seharusnya berbunyi), karena laporan dari HP yang lama offline datang terlambat.
--
-- +goose Up
ALTER TABLE canary_pings ALTER COLUMN fired_at DROP NOT NULL;
ALTER TABLE canary_pings ALTER COLUMN drift_ms DROP NOT NULL;
CREATE INDEX idx_canary_scheduled ON canary_pings (scheduled_at);

-- +goose Down
DROP INDEX idx_canary_scheduled;
DELETE FROM canary_pings WHERE fired_at IS NULL;
ALTER TABLE canary_pings ALTER COLUMN drift_ms SET NOT NULL;
ALTER TABLE canary_pings ALTER COLUMN fired_at SET NOT NULL;
