-- family_links + permission_audit (§5.2, §12.2, §12.3, §12.6): relasi pemantauan antar akun.
--
-- Peran kontekstual per relasi, bukan role global (§12.1): satu akun bisa jadi Patient untuk
-- dirinya dan Observer untuk ibunya. permission_level disimpan di baris link, bukan tabel role
-- terpisah.
--
-- Tahap 8 mengimplementasikan VIEW_BASIC/VIEW_FULL (baca saja). MANAGE_LIMITED tetap ada di CHECK
-- supaya tahap 11 (proposal + PIN) tidak perlu migrasi lagi, tapi jalur edit-nya belum dibuat.
--
-- +goose Up
CREATE TABLE family_links (
    id               uuid PRIMARY KEY,
    patient_id       uuid NOT NULL CONSTRAINT fk_links_patient REFERENCES users (id) ON DELETE CASCADE,
    observer_id      uuid CONSTRAINT fk_links_observer REFERENCES users (id) ON DELETE CASCADE,  -- NULL sampai kode diklaim
    invite_code_hash text,                     -- SHA-256 dari kode undangan, BUKAN kodenya (§12.2)
    permission_level text NOT NULL DEFAULT 'VIEW_BASIC'
        CHECK (permission_level IN ('VIEW_BASIC', 'VIEW_FULL', 'MANAGE_LIMITED')),
    status           text NOT NULL
        CHECK (status IN ('pending', 'claimed', 'active', 'revoked', 'expired')),
    expires_at       timestamptz,              -- masa berlaku kode undangan (15 menit, §12.2)
    created_at       timestamptz NOT NULL DEFAULT now(),
    activated_at     timestamptz,
    revoked_at       timestamptz
);

-- Satu relasi AKTIF per pasangan patient-observer (§5.2). Pasangan yang sudah di-revoke boleh
-- dibuat ulang nanti karena baris revoked tidak kena index parsial ini.
CREATE UNIQUE INDEX idx_link_active ON family_links (patient_id, observer_id)
    WHERE status = 'active';

-- Cari undangan dari kode saat Observer klaim. Hanya baris yang masih punya hash (pending).
CREATE INDEX idx_link_invite_hash ON family_links (invite_code_hash)
    WHERE invite_code_hash IS NOT NULL;

CREATE INDEX idx_link_patient ON family_links (patient_id);
CREATE INDEX idx_link_observer ON family_links (observer_id) WHERE observer_id IS NOT NULL;

-- Jejak audit tiap perubahan level/approve/revoke (§12.6). Sengketa "siapa yang ubah akses Ibu"
-- harus terjawab dari database, bukan ingatan.
CREATE TABLE permission_audit (
    id         uuid PRIMARY KEY,
    link_id    uuid,                           -- tanpa FK: audit harus bertahan walau link dihapus
    actor_id   uuid,
    action     text NOT NULL,                  -- 'invite' | 'claim' | 'approve' | 'reject' | 'revoke'
    from_level text,
    to_level   text,
    at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_audit_link ON permission_audit (link_id);

-- +goose Down
DROP TABLE permission_audit;
DROP TABLE family_links;
