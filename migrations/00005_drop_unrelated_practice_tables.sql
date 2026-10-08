-- +goose Up
DROP TABLE IF EXISTS penggunas;   -- anak dulu (FK ke kelas)
DROP TABLE IF EXISTS kelas;

-- +goose Down
CREATE TABLE kelas (
    id         bigserial PRIMARY KEY,
    nama_kelas varchar(100) NOT NULL,
    deskripsi  text,
    created_at timestamptz,
    updated_at timestamptz,
    deleted_at timestamptz
);
CREATE INDEX idx_kelas_deleted_at ON kelas (deleted_at);

CREATE TABLE penggunas (
    id         bigserial PRIMARY KEY,
    nama       varchar(100) NOT NULL,
    email      varchar(100) NOT NULL,
    password   varchar(255) NOT NULL,
    role       varchar(50) DEFAULT 'siswa',
    kelas_id   bigint CONSTRAINT fk_kelas_pengguna REFERENCES kelas (id),
    created_at timestamptz,
    updated_at timestamptz,
    deleted_at timestamptz
);
CREATE UNIQUE INDEX idx_penggunas_email ON penggunas (email);
CREATE INDEX idx_penggunas_deleted_at ON penggunas (deleted_at);