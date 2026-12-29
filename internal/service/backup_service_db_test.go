package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"app-kita/internal/testdb"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"github.com/google/uuid"
)

func registerTestDeviceKeys(t *testing.T, e2eeSvc service.FamilyE2EEService, userID, deviceID string) {
	t.Helper()
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen ed25519: %v", err)
	}
	xPub := make([]byte, model.X25519PublicKeyBytes)
	if _, err := rand.Read(xPub); err != nil {
		t.Fatalf("gen x25519: %v", err)
	}
	sig := ed25519.Sign(edPriv, service.DeviceKeySignPayload(deviceID, xPub))
	if err := e2eeSvc.RegisterDeviceKeys(context.Background(), userID, deviceID, model.RegisterDeviceKeysRequest{
		KeyAlgo:            model.FamilyKeyAlgoV1,
		Ed25519PublicKey:   edPub,
		X25519PublicKey:    xPub,
		X25519PublicKeySig: sig,
	}); err != nil {
		t.Fatalf("RegisterDeviceKeys: %v", err)
	}
}

func TestBackupVault_UploadDownloadAndFamilyRecoveryFlow(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	patient := testdb.User(t, tx)
	guardian := testdb.User(t, tx)
	oldPatientDev := testdb.Device(t, tx, patient, now)
	guardianDev := testdb.Device(t, tx, guardian, now)
	newPatientDev := uuid.NewString()
	if err := tx.Exec(`INSERT INTO devices (id, user_id, app_version, is_active, last_seen_at, device_name, capabilities)
		VALUES (?, ?, '1.0', false, ?, 'HP Baru Ayah', ARRAY['delivery_state'])`, newPatientDev, patient, now).Error; err != nil {
		t.Fatalf("insert new patient device: %v", err)
	}
	linkID := testdb.Link(t, tx, patient, guardian, model.LinkActive, model.LevelViewFull)

	e2eeRepo := repository.NewFamilyE2EERepository(tx)
	linkRepo := repository.NewFamilyLinkRepository(tx)
	e2eeSvc := service.NewFamilyE2EEService(e2eeRepo, linkRepo)
	backupSvc := service.NewBackupService(
		repository.NewBackupRepository(tx),
		linkRepo,
		e2eeRepo,
		repository.NewUserRepository(tx),
	)

	registerTestDeviceKeys(t, e2eeSvc, patient, oldPatientDev)
	registerTestDeviceKeys(t, e2eeSvc, guardian, guardianDev)
	registerTestDeviceKeys(t, e2eeSvc, patient, newPatientDev)

	// 1. Sebelum backup, GetMeta mengembalikan exists=false.
	meta0, err := backupSvc.GetMeta(ctx, patient)
	if err != nil || meta0.Exists {
		t.Fatalf("GetMeta awal: meta=%+v err=%v", meta0, err)
	}

	// 2. HP lama mengunggah ciphertext brankas cadangan + membungkus Backup Key untuk Guardian.
	cipherBlob := []byte("ciphertext-medicine-package-v1")
	meta1, err := backupSvc.PutVault(ctx, patient, oldPatientDev, model.PutBackupVaultRequest{
		FormatVersion:    1,
		KeyVersion:       1,
		EncryptedPayload: cipherBlob,
		ItemCount:        4,
		ControlCount:     1,
	})
	if err != nil || !meta1.Exists || meta1.ItemCount != 4 || meta1.ControlCount != 1 {
		t.Fatalf("PutVault: meta=%+v err=%v", meta1, err)
	}

	wrappedKey := make([]byte, 80)
	wrappedSig := make([]byte, 64)
	_, _ = rand.Read(wrappedKey)
	_, _ = rand.Read(wrappedSig)
	if err := backupSvc.UploadGuardianKey(ctx, patient, oldPatientDev, model.UploadGuardianKeyRequest{
		LinkID:              linkID,
		ObserverDeviceID:    guardianDev,
		KeyVersion:          1,
		WrappedBackupKey:    wrappedKey,
		WrappedBackupKeySig: wrappedSig,
	}); err != nil {
		t.Fatalf("UploadGuardianKey: %v", err)
	}

	meta2, err := backupSvc.GetMeta(ctx, patient)
	if err != nil || len(meta2.Guardians) != 1 || !meta2.Guardians[0].Ready {
		t.Fatalf("Guardian harus ready=true setelah UploadGuardianKey: %+v err=%v", meta2, err)
	}

	// 3. HP baru meminta bantuan pemulihan ke Guardian.
	out1, err := backupSvc.CreateRecoveryRequest(ctx, patient, newPatientDev, linkID)
	if err != nil || out1.Status != model.RecoveryStatusPending {
		t.Fatalf("CreateRecoveryRequest: out=%+v err=%v", out1, err)
	}

	// Idempoten: permintaan kedua mengembalikan ID yang sama.
	outDup, err := backupSvc.CreateRecoveryRequest(ctx, patient, newPatientDev, linkID)
	if err != nil || outDup.ID != out1.ID {
		t.Fatalf("CreateRecoveryRequest harus idempoten: first=%s second=%+v err=%v", out1.ID, outDup, err)
	}

	// 4. Guardian melihat permintaan masuk (membawa wrapped_backup_key + pubkey HP baru).
	incoming, err := backupSvc.ListIncomingRecoveryRequests(ctx, guardian, guardianDev)
	if err != nil || len(incoming) != 1 {
		t.Fatalf("ListIncomingRecoveryRequests: len=%d err=%v", len(incoming), err)
	}
	if !bytes.Equal(incoming[0].WrappedBackupKey, wrappedKey) || incoming[0].RequesterDeviceID != newPatientDev {
		t.Fatalf("payload incoming tidak cocok: %+v", incoming[0])
	}

	// 5. Guardian menyetujui dengan rewrapped_backup_key untuk HP baru Patient.
	rewrapped := make([]byte, 80)
	rewrappedSig := make([]byte, 64)
	_, _ = rand.Read(rewrapped)
	_, _ = rand.Read(rewrappedSig)
	if err := backupSvc.ApproveRecoveryRequest(ctx, guardian, guardianDev, out1.ID, model.ApproveRecoveryRequestBody{
		RewrappedBackupKey:    rewrapped,
		RewrappedBackupKeySig: rewrappedSig,
	}); err != nil {
		t.Fatalf("ApproveRecoveryRequest: %v", err)
	}

	// 6. HP baru mengambil status outgoing (approved + rewrapped key) & mengunduh brankas ciphertext.
	outgoing, err := backupSvc.ListOutgoingRecoveryRequests(ctx, patient, newPatientDev)
	if err != nil || len(outgoing) != 1 || outgoing[0].Status != model.RecoveryStatusApproved {
		t.Fatalf("ListOutgoingRecoveryRequests: %+v err=%v", outgoing, err)
	}
	if !bytes.Equal(outgoing[0].RewrappedBackupKey, rewrapped) || len(outgoing[0].GuardianEd25519PubKey) != 32 {
		t.Fatalf("rewrapped key / guardian pubkey tidak lengkap: %+v", outgoing[0])
	}

	dl, err := backupSvc.DownloadVault(ctx, patient)
	if err != nil || !bytes.Equal(dl.EncryptedPayload, cipherBlob) {
		t.Fatalf("DownloadVault: dl=%+v err=%v", dl, err)
	}

	// 7. Pastikan notifikasi FCM masuk untuk guardian (request) dan patient (approved).
	var reqNotif, appNotif int64
	tx.Model(&model.NotificationOutbox{}).
		Where("target_user_id = ? AND payload->'data'->>'type' = ?", guardian, model.NotifBackupRecoveryRequest).
		Count(&reqNotif)
	tx.Model(&model.NotificationOutbox{}).
		Where("target_user_id = ? AND payload->'data'->>'type' = ?", patient, model.NotifBackupRecoveryApproved).
		Count(&appNotif)
	if reqNotif != 1 || appNotif != 1 {
		t.Fatalf("mau 1 notif request & 1 notif approved, dapat req=%d app=%d", reqNotif, appNotif)
	}

	// 8. DeleteVault menghapus brankas + guardian wraps.
	if err := backupSvc.DeleteVault(ctx, patient); err != nil {
		t.Fatalf("DeleteVault: %v", err)
	}
	metaAfter, err := backupSvc.GetMeta(ctx, patient)
	if err != nil || metaAfter.Exists {
		t.Fatalf("setelah DeleteVault harus exists=false: %+v err=%v", metaAfter, err)
	}
}
