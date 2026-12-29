-- +goose Up
-- Template notifikasi tenang ke Observer ketika Patient memindahkan akun ke HP baru tanpa paket
-- data lama (HP hilang/rusak via kode email atau auto-approve 24 jam). Selaras fallback_templates.go.
INSERT INTO notification_templates (key, channel, audience, title, body, dialog_mode, dialog_badge, dialog_tone, dialog_icon, dialog_action)
VALUES
    ('device.transferred_empty', 'push', 'observer',
     '{{patient_name}} pindah ke HP baru',
     'Data obat & jadwal kontrol sebelumnya tidak ikut berpindah. Pengingat lama dihentikan sementara sampai jadwal diatur ulang.',
     'info', 'HP berganti', 'info', 'info', 'Cek status')
ON CONFLICT (key, locale) DO NOTHING;

-- +goose Down
DELETE FROM notification_templates WHERE key = 'device.transferred_empty';
