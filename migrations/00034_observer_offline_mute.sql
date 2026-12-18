-- +goose Up
-- Gaya A: Observer dapat membisukan pengulangan pengingat sementara saat HP Patient offline/mati;
-- otomatis di-reset ke false begitu HP Patient kembali online dan mengirim POST /sync.
ALTER TABLE family_links
    ADD COLUMN IF NOT EXISTS muted_while_offline boolean NOT NULL DEFAULT false;

-- Template push jujur saat HP Patient belum mengirim kabar sejak jam obat (selaras fallback_templates.go).
INSERT INTO notification_templates (key, channel, audience, title, body, dialog_mode, dialog_badge, dialog_tone, dialog_icon, dialog_action)
VALUES
    ('dose.due.offline', 'push', 'observer',
     '{{patient_name}}: belum ada kabar {{item_label}}',
     'Jadwal jam {{local_label}}, tapi HP {{patient_name}} belum mengirim kabar (mungkin offline atau mati).',
     'info', 'HP belum terhubung', 'warning', 'warning', 'Lihat jadwal'),
    ('dose.due.offline.urgent', 'push', 'observer',
     'DARURAT: belum ada kabar {{item_label}} ({{patient_name}})',
     'Jadwal jam {{local_label}}, HP {{patient_name}} belum mengirim kabar (mungkin offline atau mati). Segera hubungi {{patient_name}}.',
     'info', 'Darurat · Offline', 'danger', 'warning', 'Lihat jadwal')
ON CONFLICT (key, locale) DO NOTHING;

-- +goose Down
DELETE FROM notification_templates
WHERE key IN ('dose.due.offline', 'dose.due.offline.urgent');

ALTER TABLE family_links
    DROP COLUMN IF EXISTS muted_while_offline;
