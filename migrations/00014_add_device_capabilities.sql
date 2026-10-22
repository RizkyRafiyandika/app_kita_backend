-- capabilities (§5.2, §9.4): fitur yang didukung versi aplikasi di device ini. Sweeper tidak
-- menyimpulkan apa pun tentang aplikasi yang belum mendukung sebuah fitur -- pengguna versi lama
-- tidak boleh mendapat tuduhan palsu setelah server naik versi.
--
-- Nilai yang dikenal server saat ini: 'delivery_state' (app mencatat delivery_state + fired_at
-- dengan benar, jadi MISSED vs UNREMINDED bisa dibedakan).
--
-- +goose Up
ALTER TABLE devices ADD COLUMN capabilities text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE devices DROP COLUMN capabilities;
