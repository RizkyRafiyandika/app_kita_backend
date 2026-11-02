-- notification_templates: teks notifikasi disimpan di DB, bukan di kode. Mengubah kata-kata atau
-- menambah varian cukup lewat SQL, tanpa deploy (cache server diperbarui paling lama 60 detik).
--
-- channel  push  = dirender server (notifier.Render) lalu dikirim lewat FCM via outbox.
--          local = dirender app di HP Patient (pengingat dosis, stok). Server hanya membagikannya
--                  lewat GET /api/v1/notification-templates?channel=local.
-- audience patient | observer: siapa yang membaca notifikasi ini.
-- Placeholder {{nama}}: variabel yang tidak dikenal/kosong menjadi string kosong.
-- Varian "<key>.urgent" dipakai untuk obat berprioritas URGENT; kalau tidak ada, kunci dasarnya.
--
-- Setiap baris di sini WAJIB sama dengan notifier.fallbackTemplates (dicek test), supaya baris
-- yang terhapus tidak pernah membuat notifikasi kosong.
--
-- +goose Up
CREATE TABLE notification_templates (
    key         text        NOT NULL,
    locale      text        NOT NULL DEFAULT 'id',
    channel     text        NOT NULL CHECK (channel IN ('push', 'local')),
    audience    text        NOT NULL CHECK (audience IN ('patient', 'observer')),
    title       text        NOT NULL,
    body        text        NOT NULL,
    description text,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (key, locale)
);

-- +goose StatementBegin
INSERT INTO notification_templates (key, channel, audience, title, body, description) VALUES
-- ---- push → Observer: dosis Patient (bukan tuduhan, §9.4) ----
('dose.missed', 'push', 'observer',
 '{{patient_name}} belum menandai obat {{local_label}}',
 'Pengingat {{item_label}} jam {{local_label}} sudah tampil di HP {{patient_name}}, tapi belum ditandai. Mungkin sudah diminum dan lupa menandai.',
 'MISSED: alarm tampil, tidak ada aksi, data segar. Vars: patient_name, item_label, local_label'),
('dose.missed.urgent', 'push', 'observer',
 'Penting: {{patient_name}} belum menandai obat {{local_label}}',
 '{{item_label}} ditandai penting. Pengingatnya sudah tampil tapi belum ditandai, sebaiknya hubungi {{patient_name}} sekarang.',
 'MISSED untuk obat URGENT'),
('dose.unreminded', 'push', 'observer',
 '{{patient_name}}: pengingat {{local_label}} gagal muncul',
 'Pengingat {{item_label}} jam {{local_label}} tidak tampil di HP {{patient_name}}. Ini masalah aplikasi atau izin HP, bukan kelalaian. Bantu cek pengaturan notifikasinya.',
 'UNREMINDED: alarm gagal tampil, masalah aplikasi'),
('dose.unreminded.urgent', 'push', 'observer',
 'Penting: pengingat {{patient_name}} jam {{local_label}} gagal muncul',
 '{{item_label}} ditandai penting, tapi pengingatnya tidak tampil di HP {{patient_name}} (masalah aplikasi atau izin, bukan kelalaian). Sebaiknya ingatkan langsung.',
 'UNREMINDED untuk obat URGENT'),
('dose.no_report', 'push', 'observer',
 '{{patient_name}}: belum ada kabar obat {{local_label}}',
 'HP {{patient_name}} belum mengirim kabar untuk {{item_label}} jam {{local_label}}. Mungkin sedang offline, kabar menyusul saat tersambung.',
 'NO_REPORT: server belum tahu, bukan tuduhan'),
('dose.late_report.taken', 'push', 'observer',
 '{{patient_name}} sudah menandai obat {{local_label}}',
 'Kabar susulan: {{item_label}} jam {{local_label}} ditandai sudah diminum.',
 'LATE_REPORT status TAKEN'),
('dose.late_report.skipped', 'push', 'observer',
 '{{patient_name}} melewati obat {{local_label}}',
 'Kabar susulan: {{item_label}} jam {{local_label}} ditandai dilewati.',
 'LATE_REPORT status SKIPPED'),
('dose.late_report.missed', 'push', 'observer',
 '{{patient_name}} belum menandai obat {{local_label}}',
 'Kabar susulan: pengingat {{item_label}} jam {{local_label}} sudah tampil, tapi memang belum ditandai.',
 'LATE_REPORT status MISSED'),
('dose.late_report.unreminded', 'push', 'observer',
 '{{patient_name}}: pengingat {{local_label}} gagal muncul',
 'Kabar susulan: pengingat {{item_label}} jam {{local_label}} tidak tampil di HP {{patient_name}}. Ini masalah aplikasi atau izin HP.',
 'LATE_REPORT status UNREMINDED'),
('device.contact_lost', 'push', 'observer',
 '{{patient_name}}: HP belum mengirim kabar',
 'HP {{patient_name}} belum tersambung lebih dari 12 jam. Mungkin mati atau tanpa internet, kabar obat menyusul saat tersambung.',
 'CONTACT_LOST: device aktif diam > 12 jam'),
-- ---- push → Observer: hasil usulan Penanggung Jawab (§14.11) ----
('proposal.applied', 'push', 'observer',
 'Usulan diterima',
 'Usulan perubahan kamu sudah diterapkan.',
 'Usulan diterapkan Patient'),
('proposal.rejected', 'push', 'observer',
 'Usulan ditolak',
 'Usulan perubahan kamu tidak diterapkan.',
 'Usulan ditolak Patient'),
('proposal.expired', 'push', 'observer',
 'Usulan kedaluwarsa',
 'Usulan perubahan kamu tidak dikonfirmasi dalam 48 jam.',
 'Usulan tidak dikonfirmasi dalam 48 jam'),
-- ---- push → Patient ----
('link.claimed', 'push', 'patient',
 'Permintaan memantau',
 '{{observer_name}} ingin memantau jadwal obat kamu. Buka aplikasi untuk menyetujui atau menolak.',
 'Kode undangan diklaim. Vars: observer_name'),
('link.observer_deleted', 'push', 'patient',
 'Pemantau berhenti',
 '{{observer_name}} tidak lagi memantau kamu karena akunnya dihapus.',
 'Observer menghapus akun. Vars: observer_name'),
('proposal.created', 'push', 'patient',
 'Usulan perubahan dari Penanggung Jawab',
 'Ada usulan perubahan menunggu konfirmasi kamu.',
 'Usulan baru menunggu konfirmasi Patient'),
-- ---- local → Patient: dirender app di HP ----
('reminder.dose', 'local', 'patient',
 'Waktunya minum {{medicine_name}}',
 '{{details}}',
 'Pengingat dosis NORMAL. Vars: medicine_name, details'),
('reminder.dose.important', 'local', 'patient',
 'Penting: minum {{medicine_name}}',
 '{{details}}. Diingatkan lagi tiap 10 menit sampai ditandai.',
 'Pengingat dosis IMPORTANT'),
('reminder.dose.urgent', 'local', 'patient',
 'Sekarang: minum {{medicine_name}}',
 '{{details}}. Alarm terus berbunyi sampai ditandai.',
 'Pengingat dosis URGENT'),
('reminder.renotify', 'local', 'patient',
 'Belum ditandai: {{medicine_name}}',
 'Jadwal {{time}} masih menunggu. Sudah diminum?',
 'Pengingat ulang selama belum ditandai. Vars: medicine_name, time'),
('reminder.public', 'local', 'patient',
 'Waktunya minum obat',
 'Jadwal {{time}}',
 'Versi layar kunci: JANGAN memuat nama obat. Vars: time'),
('stock.low', 'local', 'patient',
 'Stok {{medicine_name}} hampir habis',
 'Sisa {{stock}}, cukup sekitar {{days}} hari lagi.',
 'Stok hampir habis. Vars: medicine_name, stock, days'),
('stock.empty', 'local', 'patient',
 'Stok {{medicine_name}} habis',
 'Isi ulang supaya jadwal minum tidak terputus.',
 'Stok habis. Vars: medicine_name');
-- +goose StatementEnd

-- +goose Down
DROP TABLE notification_templates;
