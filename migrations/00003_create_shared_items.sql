-- shared_items (§5.2). ID SAMA PERSIS dengan Medication.id di Room klien -- dibangkitkan klien
-- (UUIDv7), bukan server, jadi TIDAK ada DEFAULT di kolom id (§6.3).
--
-- CATATAN UNTUK KAMU ENAM BULAN LAGI (diulang dari PRD §5.2, sengaja, bukan lupa):
-- Tidak ada kolom name/dosage/note/stock/schedule di sini. Server tidak pernah memegang data
-- medis (P4) -- satu-satunya teks bebas adalah public_label, dan itu opsional, diketik Patient
-- sendiri. Jangan nambah kolom medis ke tabel ini tanpa baca §5.3 dulu.
--
-- +goose Up
CREATE TABLE shared_items (
    id          uuid PRIMARY KEY,
    patient_id  uuid NOT NULL CONSTRAINT fk_shared_items_patient REFERENCES users (id) ON DELETE CASCADE,
    public_label text,
    is_active   boolean NOT NULL DEFAULT true,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_shared_items_patient_id ON shared_items (patient_id);

-- +goose Down
DROP TABLE shared_items;
