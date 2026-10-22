-- notification_outbox (§5.2, §12.5, §13.3): pola OUTBOX TRANSAKSIONAL.
--
-- Masalah yang dipecahkan: sweeper (§12.5) ingin "tandai sudah dinotifikasi" DAN "kirim FCM"
-- terjadi sebagai satu kesatuan. Tapi FCM (jaringan eksternal) dan Postgres tidak bisa di-commit
-- atomik bersama -- kirim-lalu-tulis bisa dobel kalau crash di tengah, tulis-lalu-kirim bisa
-- hilang kalau FCM gagal. Solusinya: sweeper cuma MENULIS NIAT ke tabel ini dalam transaksinya
-- (murni DB, atomik), lalu worker terpisah membaca tabel ini dan mengirim FCM di luar transaksi,
-- dengan retry + backoff.
--
-- dedupe_key UNIQUE = kunci idempotensi. Pengiriman/penulisan ganda untuk kejadian yang sama
-- ditolak DB, jadi aman walau sweeper jalan dua kali atau worker crash setelah kirim.
--
-- +goose Up
CREATE TABLE notification_outbox (
    id             uuid PRIMARY KEY,
    target_user_id uuid NOT NULL,              -- OPAK: tahap 7 isi dengan patient_id (opsi 7a);
                                               -- tahap 8 ganti jadi observer_id. Tanpa FK biar
                                               -- outbox tidak ikut terhapus saat user dibersihkan
                                               -- sebelum notifikasinya sempat dikirim.
    payload        jsonb NOT NULL,             -- isi notifikasi (title/body/data), dibentuk sweeper
    dedupe_key     text NOT NULL UNIQUE,       -- idempotensi, mis. occurrence_id + ':' + jenis
    attempts       int NOT NULL DEFAULT 0,     -- berapa kali worker mencoba kirim
    send_after     timestamptz NOT NULL DEFAULT now(),  -- baru boleh dikirim setelah waktu ini (backoff)
    sent_at        timestamptz,                -- terisi = sudah terkirim, berhenti diproses
    last_error     text,                       -- pesan error terakhir, untuk diagnosa
    created_at     timestamptz NOT NULL DEFAULT now()
);

-- Index untuk query worker: ambil yang belum terkirim dan sudah waktunya. Partial supaya
-- menyusut seiring baris terkirim (sent_at terisi).
CREATE INDEX idx_outbox_pending ON notification_outbox (send_after) WHERE sent_at IS NULL;

-- +goose Down
DROP TABLE notification_outbox;
