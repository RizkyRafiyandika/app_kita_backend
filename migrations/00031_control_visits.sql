-- +goose Up
-- Jadwal kontrol dokter & daftar antrean (Privasi P4: hanya metadata aman yang naik ke server;
-- nama dokter, RS, nomor antrean, catatan persiapan, dan ringkasan/audio tetap 100% lokal di HP).
CREATE TABLE IF NOT EXISTS control_visits (
    id                    uuid PRIMARY KEY,
    patient_id            uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    public_label          varchar(80),
    status                varchar(24) NOT NULL
        CHECK (status IN ('WAITING_TICKET', 'SCHEDULED', 'IN_PROGRESS', 'COMPLETED', 'CANCELLED')),
    target_date           varchar(10),
    ticket_open_at        timestamptz,
    ticket_open_label     varchar(5),
    scheduled_at          timestamptz,
    scheduled_local_date  varchar(10),
    scheduled_local_label varchar(5),
    referral_expires_date varchar(10),
    notify_observer       boolean NOT NULL DEFAULT true,
    need_help_booking     boolean NOT NULL DEFAULT false,
    client_rev            bigint NOT NULL DEFAULT 1 CHECK (client_rev >= 1),
    deleted_at            timestamptz,
    updated_at            timestamptz NOT NULL DEFAULT now(),
    created_at            timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_control_visits_patient_active
    ON control_visits (patient_id, updated_at DESC)
    WHERE deleted_at IS NULL AND status IN ('WAITING_TICKET', 'SCHEDULED', 'IN_PROGRESS');

CREATE INDEX IF NOT EXISTS idx_control_visits_sweep_war_ticket
    ON control_visits (ticket_open_at)
    WHERE deleted_at IS NULL AND notify_observer = true AND status = 'WAITING_TICKET' AND ticket_open_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_control_visits_sweep_scheduled
    ON control_visits (scheduled_at)
    WHERE deleted_at IS NULL AND notify_observer = true AND status = 'SCHEDULED' AND scheduled_at IS NOT NULL;

-- Template notifikasi keluarga untuk jadwal kontrol dokter (selaras fallback_templates.go).
INSERT INTO notification_templates (key, channel, audience, title, body, dialog_mode, dialog_badge, dialog_tone, dialog_icon, dialog_action)
VALUES
    ('control.war_ticket', 'push', 'observer',
     '{{patient_name}} butuh bantuan daftar antrean',
     'Pendaftaran {{control_label}} dibuka jam {{local_label}} (sekitar 15 menit lagi).',
     'info', 'Bantu daftar antrean', 'warning', 'warning', 'Lihat kabar'),
    ('control.upcoming', 'push', 'observer',
     'Pengingat besok: {{patient_name}} ada jadwal kontrol',
     '{{control_label}} terjadwal {{local_date}} jam {{local_label}}.',
     'info', 'Jadwal kontrol', 'info', 'info', 'Lihat kabar'),
    ('control.referral_expiring', 'push', 'observer',
     'Rujukan {{patient_name}} segera berakhir',
     'Masa berlaku rujukan untuk {{control_label}} berakhir pada {{referral_date}}.',
     'info', 'Rujukan BPJS', 'warning', 'warning', 'Lihat kabar')
ON CONFLICT (key, locale) DO NOTHING;

-- +goose Down
DELETE FROM notification_templates
WHERE key IN ('control.war_ticket', 'control.upcoming', 'control.referral_expiring');

DROP TABLE IF EXISTS control_visits;
