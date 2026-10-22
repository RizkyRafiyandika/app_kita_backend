-- proposal_id (§12.6): "Proposal yang diterapkan maupun ditolak masuk permission_audit" --
-- sengketa "siapa yang ubah dosis Ibu" harus terjawab dari database. Kolom level tidak cukup
-- untuk itu; baris audit proposal menunjuk proposal-nya lewat kolom ini. Tanpa FK, sama dengan
-- link_id: audit harus bertahan walau barisnya dihapus.
--
-- +goose Up
ALTER TABLE permission_audit ADD COLUMN proposal_id uuid;

-- +goose Down
ALTER TABLE permission_audit DROP COLUMN proposal_id;
