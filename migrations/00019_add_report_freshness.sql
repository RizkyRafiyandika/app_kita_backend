-- Kesegaran data sebelum menyimpulkan (§9.4, P2). Server hanya tahu apa yang sudah naik dari HP.
-- Kalau HP Patient offline setelah alarm tampil lalu dosisnya ditandai TAKEN, server masih
-- melihat outcome='NONE' dan akan mengabarkan "Ibu belum menandai obat" -- tuduhan palsu.
--
-- Aturannya: MISSED/UNREMINDED hanya boleh disimpulkan kalau HP sudah sync SETELAH jendela
-- tutup (users.last_sync_at >= due_at + window_min). Setiap sync membawa semua perubahan lokal
-- yang belum naik, dan hanya device aktif yang boleh sync, jadi sync sesudah jendela tutup berarti
-- status dosis itu di server adalah status terbaru. Sebelum itu statusnya NO_REPORT: "belum ada
-- kabar", bukan tuduhan.
--
-- sync_requested_at: sweeper meminta HP sync lewat FCM data message (sekali per occurrence).
-- no_report_at: HP tidak menjawab dalam masa tunggu, keluarga sudah dikabari "belum ada kabar".
-- Baris dengan no_report_at terisi tetap ditunggu sampai datanya masuk (lalu kabar susulan) atau
-- terlalu basi. Kedua kolom diisi sweeper, bukan klien (tidak ada di model sync).
--
-- +goose Up
ALTER TABLE occurrences
    ADD COLUMN sync_requested_at timestamptz,
    ADD COLUMN no_report_at timestamptz;

-- Baris yang menunggu data susulan. Kecil: hanya dosis yang pernah dikabarkan "belum ada kabar".
CREATE INDEX idx_occ_awaiting_report ON occurrences (due_at)
    WHERE no_report_at IS NOT NULL AND swept_at IS NULL;

-- reported_status: status yang boleh DIKATAKAN ke keluarga. Membungkus occurrence_status() --
-- logika status tetap satu tempat (P5); fungsi ini hanya menurunkan MISSED/UNREMINDED menjadi
-- NO_REPORT selama HP belum mengirim kabar sejak jendela tutup.
-- +goose StatementBegin
CREATE FUNCTION reported_status(outcome text, delivery_state text, due_at timestamptz, window_min int, last_sync_at timestamptz)
RETURNS text
LANGUAGE sql STABLE AS $$
    SELECT CASE
        WHEN s.status IN ('MISSED', 'UNREMINDED')
             AND (last_sync_at IS NULL OR last_sync_at < due_at + make_interval(mins => window_min))
            THEN 'NO_REPORT'
        ELSE s.status
    END
    FROM (SELECT occurrence_status(outcome, delivery_state, due_at, window_min) AS status) AS s
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION reported_status(text, text, timestamptz, int, timestamptz);
DROP INDEX idx_occ_awaiting_report;
ALTER TABLE occurrences
    DROP COLUMN no_report_at,
    DROP COLUMN sync_requested_at;
