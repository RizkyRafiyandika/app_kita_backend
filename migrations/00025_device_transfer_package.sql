-- Data obat ikut pindah HP (auth.md §1.11). Server tetap tidak memegang data medis (P4): HP baru
-- membuat pasangan kunci sekali pakai dan hanya mengirim KUNCI PUBLIK-nya; HP lama mengunci ekspor
-- datanya dengan kunci itu saat menekan Izinkan; server cuma menitipkan hasil terkuncinya sampai HP
-- baru mengambil, lalu menghapusnya.
--
-- recipient_public_key: kunci publik HP tujuan (base64). Bukan rahasia, tapi dibatasi panjangnya
-- supaya kolom ini tidak jadi tempat titip data sembarangan.
--
-- device_transfer_packages: HANYA ciphertext. Server tidak punya kunci untuk membukanya. Dihapus
-- setelah HP baru mengonfirmasi impor (DELETE .../package) atau oleh janitor setelah 7 hari.
--
-- +goose Up
ALTER TABLE device_transfers ADD COLUMN recipient_public_key text
    CONSTRAINT chk_device_transfers_public_key CHECK (recipient_public_key IS NULL OR length(recipient_public_key) <= 512);

CREATE TABLE device_transfer_packages (
    transfer_id uuid        PRIMARY KEY CONSTRAINT fk_device_transfer_packages_transfer
                            REFERENCES device_transfers (id) ON DELETE CASCADE,
    payload     bytea       NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
-- Janitor menghapus titipan yang tidak pernah diambil.
CREATE INDEX idx_device_transfer_packages_created ON device_transfer_packages (created_at);

-- +goose Down
DROP TABLE device_transfer_packages;
ALTER TABLE device_transfers DROP COLUMN recipient_public_key;
