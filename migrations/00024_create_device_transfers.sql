-- Pindah HP dengan persetujuan HP lama (auth.md §1.11, PRD §12.4). Satu akun hanya boleh dipakai
-- di satu HP. HP baru tidak lagi bisa mengambil alih diam-diam: ia membuat permintaan pindah, HP
-- lama menerima push dan bisa Izinkan / Tolak. Tanpa jawaban, permintaan disetujui otomatis saat
-- auto_approve_at (24 jam) -- jalan keluar kalau HP lama hilang atau rusak.
--
-- devices.device_name: nama HP yang ditampilkan ke pengguna ("Samsung Galaxy A54"), dikirim app
-- lewat POST /devices. Bukan pengenal; boleh kosong.
--
-- notification_outbox.target_device_id: push untuk SATU device tertentu (permintaan pindah ke HP
-- lama, kabar "akunmu dipindahkan"), bukan ke device aktif user. HP lama yang dipindahkan sudah
-- nonaktif, jadi jalur biasa (device aktif) tidak akan sampai ke sana.
--
-- +goose Up
ALTER TABLE devices ADD COLUMN device_name varchar(64);

CREATE TABLE device_transfers (
    id              uuid        PRIMARY KEY,
    user_id         uuid        NOT NULL CONSTRAINT fk_device_transfers_user REFERENCES users (id) ON DELETE CASCADE,
    from_device_id  uuid        NOT NULL CONSTRAINT fk_device_transfers_from REFERENCES devices (id) ON DELETE CASCADE,
    to_device_id    uuid        NOT NULL CONSTRAINT fk_device_transfers_to REFERENCES devices (id) ON DELETE CASCADE,
    status          text        NOT NULL CHECK (status IN ('pending', 'completed', 'rejected', 'cancelled', 'expired')),
    auto_approve_at timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    resolved_at     timestamptz
);
-- Paling banyak satu permintaan yang sedang menunggu per akun.
CREATE UNIQUE INDEX idx_device_transfers_one_pending ON device_transfers (user_id) WHERE status = 'pending';
-- Janitor menyetujui otomatis yang lewat waktu.
CREATE INDEX idx_device_transfers_due ON device_transfers (auto_approve_at) WHERE status = 'pending';

ALTER TABLE notification_outbox ADD COLUMN target_device_id uuid;

-- +goose StatementBegin
INSERT INTO notification_templates (key, channel, audience, title, body, description) VALUES
('device.transfer_request', 'push', 'patient',
 'Izinkan pindah ke HP lain?',
 '{{to_device_name}} ingin memakai akun kamu. Buka App Kita untuk menyetujui atau menolak. Tanpa jawaban, pindah otomatis disetujui dalam 24 jam.',
 'Ke HP aktif saat HP lain minta pindah. Vars: to_device_name'),
('session.moved', 'push', 'patient',
 'Akunmu dipindahkan ke HP lain',
 'Pengingat obat sekarang aktif di {{to_device_name}}. Pengingat di HP ini dihentikan.',
 'Ke HP lama setelah pindah selesai. Vars: to_device_name');
-- +goose StatementEnd

-- +goose Down
DELETE FROM notification_templates WHERE key IN ('device.transfer_request', 'session.moved');
ALTER TABLE notification_outbox DROP COLUMN target_device_id;
DROP TABLE device_transfers;
ALTER TABLE devices DROP COLUMN device_name;
