-- template_models dibuat AutoMigrate dari TemplateModel (modul contoh, bukan fitur). Kodenya
-- (model/handler/service/repository + wiring routes.go) sudah dihapus. Tabelnya menyisa sampai
-- migration ini karena AutoMigrate tidak pernah menghapus apa pun secara otomatis.
--
-- +goose Up
DROP TABLE IF EXISTS template_models;

-- +goose Down
CREATE TABLE template_models (
    id         bigserial PRIMARY KEY,
    name       varchar(100) NOT NULL,
    created_at timestamptz,
    updated_at timestamptz,
    deleted_at timestamptz
);
CREATE INDEX idx_template_models_deleted_at ON template_models (deleted_at);
