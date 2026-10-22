-- swept_at (§12.5 "AND belum pernah dinotifikasikan"): kapan sweeper selesai menimbang
-- occurrence ini. Sebelumnya duplikasi hanya dicegah dedupe_key di outbox, sehingga setiap tick
-- membaca ulang SEMUA dosis terlewat sepanjang sejarah -- dosis MISSED tetap outcome='NONE'
-- selamanya, jadi index parsialnya tidak pernah menyusut.
--
-- idx_occ_sweep sekarang mencakup SNOOZED juga: dosis yang ditunda lalu dibiarkan diturunkan
-- occurrence_status() menjadi MISSED/UNREMINDED, jadi keluarga harus tetap dikabari. PRD §5.2
-- menulis outcome='NONE' saja; penyimpangan ini disengaja dan dicatat di docs/notification.md.
--
-- +goose Up
ALTER TABLE occurrences ADD COLUMN swept_at timestamptz;

DROP INDEX idx_occ_sweep;
CREATE INDEX idx_occ_sweep ON occurrences (due_at)
    WHERE outcome IN ('NONE', 'SNOOZED') AND swept_at IS NULL;

-- +goose Down
DROP INDEX idx_occ_sweep;
CREATE INDEX idx_occ_sweep ON occurrences (due_at) WHERE outcome = 'NONE';
ALTER TABLE occurrences DROP COLUMN swept_at;
