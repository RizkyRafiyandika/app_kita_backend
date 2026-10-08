-- last_sync_at (§5.2): kapan terakhir Patient ini sync. Dipakai bareng horizon_until, diisi tiap
-- POST /v1/sync sukses.
--
-- +goose Up
ALTER TABLE users ADD COLUMN last_sync_at timestamptz;

-- +goose Down
ALTER TABLE users DROP COLUMN last_sync_at;
