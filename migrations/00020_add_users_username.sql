-- username (§5.2): identifier login alternatif selain email. Opsional (nullable) supaya akun lama
-- tanpa username tetap valid, dan supaya register tidak wajib mengisinya. Unik case-insensitive
-- lewat index pada lower(username) -- menghindari dependency extension citext tapi tetap menjamin
-- "Budi" dan "budi" tidak bisa dipakai dua akun berbeda. Login menerima email ATAU username.
--
-- +goose Up
ALTER TABLE users ADD COLUMN username text;
CREATE UNIQUE INDEX idx_users_username_lower ON users (lower(username)) WHERE username IS NOT NULL;

-- +goose Down
DROP INDEX idx_users_username_lower;
ALTER TABLE users DROP COLUMN username;
