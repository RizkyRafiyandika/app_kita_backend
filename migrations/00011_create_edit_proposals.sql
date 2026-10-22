-- Tahap 11 (§5.2, §6.4, §12.3, §14.11): Penanggung Jawab (MANAGE_LIMITED) mengajukan perubahan
-- jadwal/dosis/stok lewat PROPOSAL yang digerbangi step-up PIN. Server cuma kotak surat; HP
-- Patient yang menerapkan.
--
-- +goose Up

-- PIN step-up Patient. TIDAK diisi saat register -- Patient mengaktifkannya sendiri kapan dia
-- siap punya Penanggung Jawab. NULL manage_pin_hash = fitur MANAGE_LIMITED nonaktif untuk dia.
ALTER TABLE users ADD COLUMN manage_pin_hash text;
ALTER TABLE users ADD COLUMN manage_pin_set_at timestamptz;

-- Rate limit percobaan PIN, TERPISAH dari throttle login. Dicek 5 gagal / 15 menit per
-- (patient_id, actor_id) SEBELUM bcrypt.Compare (§12.6). Baris sukses ikut disimpan untuk audit.
CREATE TABLE pin_attempts (
    id           uuid PRIMARY KEY,
    patient_id   uuid NOT NULL CONSTRAINT fk_pin_patient REFERENCES users (id) ON DELETE CASCADE,
    actor_id     uuid NOT NULL CONSTRAINT fk_pin_actor REFERENCES users (id),
    succeeded    boolean NOT NULL,
    attempted_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_pin_attempts_sweep ON pin_attempts (patient_id, actor_id, attempted_at);

-- Kotak surat proposal. Server TIDAK PERNAH menerapkan proposed_value ke shared_items/
-- occurrences -- cuma menyimpan niat + memberi tahu HP Patient. Penerapan terjadi di Room (§6.4).
CREATE TABLE edit_proposals (
    id             uuid PRIMARY KEY,                 -- UUIDv7 dari klien (app Penanggung Jawab)
    patient_id     uuid NOT NULL CONSTRAINT fk_prop_patient REFERENCES users (id) ON DELETE CASCADE,
    link_id        uuid NOT NULL CONSTRAINT fk_prop_link REFERENCES family_links (id) ON DELETE CASCADE,
    proposed_by    uuid NOT NULL CONSTRAINT fk_prop_by REFERENCES users (id),
    item_id        uuid NOT NULL,                    -- OPAK, sama seperti shared_items.id, tanpa FK (alasan sama §5.2)
    field          text NOT NULL
        CHECK (field IN ('SCHEDULE_TIMES', 'DOSAGE_NOTE', 'STOCK_COUNT')),
    proposed_value jsonb NOT NULL,                   -- bentuk tergantung field, divalidasi di service
    status         text NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'applied', 'rejected', 'cancelled', 'expired')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL,             -- now()+48h; lewat -> 'expired', bukan auto-apply
    resolved_at    timestamptz
);
CREATE INDEX idx_proposal_pending ON edit_proposals (patient_id) WHERE status = 'pending';
CREATE INDEX idx_proposal_link ON edit_proposals (link_id);

-- +goose Down
DROP TABLE edit_proposals;
DROP TABLE pin_attempts;
ALTER TABLE users DROP COLUMN manage_pin_set_at;
ALTER TABLE users DROP COLUMN manage_pin_hash;
