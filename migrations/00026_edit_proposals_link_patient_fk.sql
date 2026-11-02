-- edit_proposals.patient_id bergantung transitif lewat link_id (family_links.patient_id): pelanggaran
-- 3NF. Kolomnya tetap disimpan karena dipakai indeks idx_proposal_pending dan query "proposal milik
-- patient ini", tapi konsistensinya sekarang dijamin database, bukan cuma oleh kode (ManageService
-- memang mengambil patient_id dari link, tapi baris yang ditulis jalur lain bisa saja melenceng).
--
-- Caranya FK gabungan (link_id, patient_id) -> family_links (id, patient_id). Postgres mewajibkan
-- target FK punya UNIQUE yang persis sama, jadi family_links dapat UNIQUE (id, patient_id) -- secara
-- logika redundan dengan PK id, tapi itu syarat teknis FK gabungan. FK lama fk_prop_link (link_id
-- saja) jadi tercakup FK baru, ikut ON DELETE CASCADE, jadi dihapus.
--
-- +goose Up
ALTER TABLE family_links
    ADD CONSTRAINT uq_family_links_id_patient UNIQUE (id, patient_id);

ALTER TABLE edit_proposals
    ADD CONSTRAINT fk_prop_link_patient FOREIGN KEY (link_id, patient_id)
        REFERENCES family_links (id, patient_id) ON DELETE CASCADE;

ALTER TABLE edit_proposals DROP CONSTRAINT fk_prop_link;

-- +goose Down
ALTER TABLE edit_proposals
    ADD CONSTRAINT fk_prop_link FOREIGN KEY (link_id) REFERENCES family_links (id) ON DELETE CASCADE;

ALTER TABLE edit_proposals DROP CONSTRAINT fk_prop_link_patient;

ALTER TABLE family_links DROP CONSTRAINT uq_family_links_id_patient;
