-- abandoned_at (§14.10): worker berhenti mencoba setelah batas percobaan. Tanpa ini, target yang
-- tidak punya device aktif dicoba ulang setiap 30 menit selamanya, dan notifikasi basi ("obat
-- jam 07:00") bisa terkirim berhari-hari kemudian.
--
-- acknowledged_at + escalation_level (§22): dipasang sekarang, nullable dan belum dipakai, supaya
-- eskalasi ke Observer cadangan nanti tidak butuh migrasi.
--
-- +goose Up
ALTER TABLE notification_outbox ADD COLUMN abandoned_at timestamptz;
ALTER TABLE notification_outbox ADD COLUMN acknowledged_at timestamptz;
ALTER TABLE notification_outbox ADD COLUMN escalation_level int;

DROP INDEX idx_outbox_pending;
CREATE INDEX idx_outbox_pending ON notification_outbox (send_after)
    WHERE sent_at IS NULL AND abandoned_at IS NULL;

-- +goose Down
DROP INDEX idx_outbox_pending;
CREATE INDEX idx_outbox_pending ON notification_outbox (send_after) WHERE sent_at IS NULL;
ALTER TABLE notification_outbox DROP COLUMN escalation_level;
ALTER TABLE notification_outbox DROP COLUMN acknowledged_at;
ALTER TABLE notification_outbox DROP COLUMN abandoned_at;
