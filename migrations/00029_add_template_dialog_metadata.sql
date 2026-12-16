-- Tambahkan metadata tampilan dialog foreground ke tabel notification_templates agar badge,
-- tone, ikon, mode interaksi, dan label tombol ikut dikelola penuh dari DB tanpa rilis ulang
-- backend atau aplikasi Android.
--
-- +goose Up
ALTER TABLE notification_templates
    ADD COLUMN dialog_mode   text CHECK (dialog_mode IS NULL OR dialog_mode IN ('info', 'link_approval', 'proposal_decision')),
    ADD COLUMN dialog_badge  text,
    ADD COLUMN dialog_tone   text CHECK (dialog_tone IS NULL OR dialog_tone IN ('success', 'warning', 'danger', 'info')),
    ADD COLUMN dialog_icon   text CHECK (dialog_icon IS NULL OR dialog_icon IN ('check', 'edit', 'group', 'warning', 'info')),
    ADD COLUMN dialog_action text;

-- +goose StatementBegin
UPDATE notification_templates
SET dialog_mode = 'link_approval',
    dialog_badge = 'Permintaan pantau',
    dialog_tone = 'warning',
    dialog_icon = 'group',
    dialog_action = NULL
WHERE key = 'link.claimed' AND locale = 'id';

UPDATE notification_templates
SET dialog_mode = 'info',
    dialog_badge = 'Pembaruan keluarga',
    dialog_tone = 'info',
    dialog_icon = 'group',
    dialog_action = 'Buka Keluarga'
WHERE key = 'link.observer_deleted' AND locale = 'id';

UPDATE notification_templates
SET dialog_mode = 'proposal_decision',
    dialog_badge = 'Usulan baru',
    dialog_tone = 'warning',
    dialog_icon = 'edit',
    dialog_action = NULL
WHERE key = 'proposal.created' AND locale = 'id';

UPDATE notification_templates
SET dialog_mode = 'info',
    dialog_badge = 'Diterima',
    dialog_tone = 'success',
    dialog_icon = 'check',
    dialog_action = 'Lihat jadwal'
WHERE key = 'proposal.applied' AND locale = 'id';

UPDATE notification_templates
SET dialog_mode = 'info',
    dialog_badge = 'Ditolak',
    dialog_tone = 'warning',
    dialog_icon = 'warning',
    dialog_action = 'Lihat jadwal'
WHERE key = 'proposal.rejected' AND locale = 'id';

UPDATE notification_templates
SET dialog_mode = 'info',
    dialog_badge = 'Kedaluwarsa',
    dialog_tone = 'warning',
    dialog_icon = 'warning',
    dialog_action = 'Lihat jadwal'
WHERE key = 'proposal.expired' AND locale = 'id';
-- +goose StatementEnd

-- +goose Down
ALTER TABLE notification_templates
    DROP COLUMN IF EXISTS dialog_action,
    DROP COLUMN IF EXISTS dialog_icon,
    DROP COLUMN IF EXISTS dialog_tone,
    DROP COLUMN IF EXISTS dialog_badge,
    DROP COLUMN IF EXISTS dialog_mode;
