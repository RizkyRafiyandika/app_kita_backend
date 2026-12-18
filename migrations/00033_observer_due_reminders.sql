-- +goose Up
-- Pengingat aktif ke Observer berdasarkan urgensi obat (NORMAL 1x, IMPORTANT maks 6x tiap 10 mnt,
-- URGENT maks 12x tiap 5 mnt) selama jendela dosis masih buka, serta sinkronisasi snoozed_until
-- agar jadwal ulang Observer bergeser mengikuti tombol Tunda dari HP Patient.
ALTER TABLE occurrences
    ADD COLUMN IF NOT EXISTS snoozed_until timestamptz,
    ADD COLUMN IF NOT EXISTS observer_remind_count int NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS observer_next_remind_at timestamptz;

CREATE INDEX IF NOT EXISTS idx_occ_due_remind
    ON occurrences (due_at)
    WHERE outcome IN ('NONE', 'SNOOZED') AND notify_observer = true AND swept_at IS NULL;

-- Template push ke Observer untuk pengingat saat jam minum tiba (selaras fallback_templates.go).
INSERT INTO notification_templates (key, channel, audience, title, body, dialog_mode, dialog_badge, dialog_tone, dialog_icon, dialog_action)
VALUES
    ('dose.due', 'push', 'observer',
     'Waktunya {{item_label}} untuk {{patient_name}}',
     'Jadwal jam {{local_label}}. Belum ditandai sudah diminum.',
     'info', 'Waktunya minum', 'info', 'info', 'Lihat jadwal'),
    ('dose.due.important', 'push', 'observer',
     'Penting: {{item_label}} untuk {{patient_name}}',
     'Jadwal jam {{local_label}}. Pengingat diulang tiap 10 menit sampai ditandai.',
     'info', 'Obat penting', 'warning', 'warning', 'Lihat jadwal'),
    ('dose.due.urgent', 'push', 'observer',
     'DARURAT: {{item_label}} untuk {{patient_name}}',
     'Jadwal jam {{local_label}}. Segera bantu ingatkan {{patient_name}} sekarang.',
     'info', 'Obat darurat', 'danger', 'warning', 'Lihat jadwal'),
    ('dose.due.repeat', 'push', 'observer',
     'Belum ditandai: {{item_label}} ({{patient_name}})',
     'Jadwal jam {{local_label}} masih menunggu. Bantu ingatkan {{patient_name}}.',
     'info', 'Pengingat ulang', 'warning', 'warning', 'Lihat jadwal'),
    ('dose.due.repeat.urgent', 'push', 'observer',
     'DARURAT: {{patient_name}} belum menandai {{item_label}}',
     'Jadwal jam {{local_label}} masih belum ditandai. Segera hubungi {{patient_name}}.',
     'info', 'Darurat · Ulang', 'danger', 'warning', 'Lihat jadwal')
ON CONFLICT (key, locale) DO NOTHING;

-- +goose Down
DELETE FROM notification_templates
WHERE key IN ('dose.due', 'dose.due.important', 'dose.due.urgent', 'dose.due.repeat', 'dose.due.repeat.urgent');

DROP INDEX IF EXISTS idx_occ_due_remind;

ALTER TABLE occurrences
    DROP COLUMN IF EXISTS observer_next_remind_at,
    DROP COLUMN IF EXISTS observer_remind_count,
    DROP COLUMN IF EXISTS snoozed_until;
