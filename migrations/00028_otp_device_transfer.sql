-- Pindah HP tanpa persetujuan HP lama (hilang / di-reset): HP tujuan membuktikan akses ke email akun
-- dengan kode OTP, lalu pindah langsung selesai tanpa menunggu 24 jam (auth.md §1.11, §1.13).
--
-- +goose Up
ALTER TABLE email_otps DROP CONSTRAINT chk_email_otps_purpose;
ALTER TABLE email_otps ADD CONSTRAINT chk_email_otps_purpose
    CHECK (purpose IN ('verify_email', 'reset_password', 'device_transfer'));

-- +goose Down
DELETE FROM email_otps WHERE purpose = 'device_transfer';
ALTER TABLE email_otps DROP CONSTRAINT chk_email_otps_purpose;
ALTER TABLE email_otps ADD CONSTRAINT chk_email_otps_purpose
    CHECK (purpose IN ('verify_email', 'reset_password'));
