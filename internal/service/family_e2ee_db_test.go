package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"app-kita/internal/testdb"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFamilyE2EE_RegisterWrapSyncReBACAndDowngrade(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	patient := testdb.User(t, tx)
	observer := testdb.User(t, tx)
	stranger := testdb.User(t, tx)
	patientDev := testdb.Device(t, tx, patient, now)
	observerDev := testdb.Device(t, tx, observer, now)
	strangerDev := testdb.Device(t, tx, stranger, now)
	linkID := testdb.Link(t, tx, patient, observer, model.LinkActive, model.LevelViewBasic)

	linkRepo := repository.NewFamilyLinkRepository(tx)
	e2eeRepo := repository.NewFamilyE2EERepository(tx)
	e2eeSvc := service.NewFamilyE2EEService(e2eeRepo, linkRepo)
	linkSvc := service.NewFamilyLinkServiceWithE2EE(linkRepo, repository.NewUserRepository(tx), e2eeRepo)
	syncSvc := service.NewSyncServiceWithLinks(repository.NewSyncRepository(tx), linkRepo)
	obsSvc := service.NewObservedServiceWithE2EE(
		linkRepo,
		repository.NewOccurrenceRepository(tx),
		repository.NewUserRepository(tx),
		repository.NewDeviceRepository(tx),
		repository.NewManageRepository(tx),
		repository.NewControlVisitRepository(tx),
		e2eeRepo,
	)

	// Generate real Ed25519 + X25519 keys for both devices.
	pEdPub, pEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	pXPriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	pXPub := pXPriv.PublicKey().Bytes()
	pXSig := ed25519.Sign(pEdPriv, service.DeviceKeySignPayload(patientDev, pXPub))

	oEdPub, oEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	oXPriv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	oXPub := oXPriv.PublicKey().Bytes()
	oXSig := ed25519.Sign(oEdPriv, service.DeviceKeySignPayload(observerDev, oXPub))

	// Invalid signature must be rejected.
	badSig := append([]byte(nil), pXSig...)
	badSig[0] ^= 0xFF
	if err := e2eeSvc.RegisterDeviceKeys(ctx, patient, patientDev, model.RegisterDeviceKeysRequest{
		KeyAlgo: model.FamilyKeyAlgoV1, Ed25519PublicKey: pEdPub, X25519PublicKey: pXPub, X25519PublicKeySig: badSig,
	}); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid sig, got %v", err)
	}

	// Valid registration for patient & observer devices.
	if err := e2eeSvc.RegisterDeviceKeys(ctx, patient, patientDev, model.RegisterDeviceKeysRequest{
		KeyAlgo: model.FamilyKeyAlgoV1, Ed25519PublicKey: pEdPub, X25519PublicKey: pXPub, X25519PublicKeySig: pXSig,
	}); err != nil {
		t.Fatalf("register patient keys failed: %v", err)
	}
	if err := e2eeSvc.RegisterDeviceKeys(ctx, observer, observerDev, model.RegisterDeviceKeysRequest{
		KeyAlgo: model.FamilyKeyAlgoV1, Ed25519PublicKey: oEdPub, X25519PublicKey: oXPub, X25519PublicKeySig: oXSig,
	}); err != nil {
		t.Fatalf("register observer keys failed: %v", err)
	}

	// Helper to create a signed wrapped_fdk blob.
	signWrap := func(targetDev string, kv int, blob []byte) []byte {
		aad := fmt.Sprintf("%s|%s|%d", linkID, targetDev, kv)
		msg := append([]byte(aad), blob...)
		return ed25519.Sign(pEdPriv, msg)
	}
	wrappedBlob := make([]byte, 80)
	_, _ = rand.Read(wrappedBlob)

	// Upload key while VIEW_BASIC must be rejected.
	if err := e2eeSvc.UploadLinkKey(ctx, patient, patientDev, linkID, model.UploadLinkKeyRequest{
		KeyVersion: 1, ObserverDeviceID: observerDev, WrappedFDK: wrappedBlob, WrappedFDKSig: signWrap(observerDev, 1, wrappedBlob),
	}); !errors.Is(err, service.ErrKeyLevelForbidden) {
		t.Fatalf("expected ErrKeyLevelForbidden for VIEW_BASIC, got %v", err)
	}

	// Sync encrypted item + encrypted control visit (with optional notes payload).
	kv := 1
	itemID := uuid.Must(uuid.NewV7()).String()
	occID := uuid.Must(uuid.NewV7()).String()
	ctrlID := uuid.Must(uuid.NewV7()).String()
	doneCtrlID := uuid.Must(uuid.NewV7()).String()
	itemCT := []byte("ciphertext-item-0123456789abcdef")
	ctrlCT := []byte("ciphertext-ctrl-0123456789abcdef")
	notesCT := []byte("ciphertext-notes-0123456789abcdef")
	todayDate := model.DateOnly(now)
	if _, err := syncSvc.Sync(ctx, patient, patientDev, model.SyncRequest{
		HorizonUntil: now.Add(14 * 24 * time.Hour),
		Items: []model.SharedItem{
			{ID: itemID, PublicLabel: strPtrTest("Obat pagi"), IsActive: true, KeyVersion: &kv, EncryptedPayload: itemCT},
		},
		Occurrences: []model.Occurrence{
			{ID: occID, ItemID: itemID, DueAt: now.Add(time.Hour), WindowMin: 120, LocalLabel: "08:00", LocalDate: todayDate, DeliveryState: model.DeliveryUnknown, Outcome: model.OutcomeNone, NotifyObserver: true, ClientRev: 1},
		},
		ControlVisits: []model.ControlVisit{
			{ID: ctrlID, PublicLabel: strPtrTest("Kontrol rutin"), Status: model.ControlScheduled, NotifyObserver: true, ClientRev: 1, KeyVersion: &kv, EncryptedPayload: ctrlCT},
			{ID: doneCtrlID, PublicLabel: strPtrTest("Kontrol lalu"), Status: model.ControlCompleted, NotifyObserver: true, ClientRev: 1, KeyVersion: &kv, EncryptedPayload: ctrlCT, EncryptedNotesPayload: notesCT},
		},
	}); err != nil {
		t.Fatalf("sync encrypted payloads failed: %v", err)
	}

	// VIEW_BASIC: neither crypto nor item_secrets nor encrypted_payload may be returned.
	obsCtx := service.WithCallerDeviceID(ctx, observerDev)
	basicToday, err := obsSvc.Today(obsCtx, observer, patient, "")
	if err != nil {
		t.Fatalf("Today VIEW_BASIC failed: %v", err)
	}
	if basicToday.Crypto != nil || len(basicToday.ItemSecrets) != 0 || basicToday.LinkID != "" {
		t.Fatalf("VIEW_BASIC leaked crypto metadata: %+v", basicToday)
	}
	if len(basicToday.ControlVisits) != 1 || len(basicToday.ControlVisits[0].EncryptedPayload) != 0 {
		t.Fatalf("VIEW_BASIC leaked control ciphertext or completed visit: %+v", basicToday.ControlVisits)
	}

	// Upgrade to VIEW_FULL -> list key targets -> reject stranger device -> upload valid key.
	if err := linkSvc.SetLevel(ctx, patient, linkID, model.LevelViewFull); err != nil {
		t.Fatalf("SetLevel VIEW_FULL failed: %v", err)
	}
	targets, err := e2eeSvc.ListKeyTargets(ctx, patient)
	if err != nil || len(targets) != 1 || len(targets[0].Devices) != 1 || targets[0].Devices[0].DeviceID != observerDev {
		t.Fatalf("unexpected key targets: %+v err=%v", targets, err)
	}
	if err := e2eeSvc.UploadLinkKey(ctx, patient, patientDev, linkID, model.UploadLinkKeyRequest{
		KeyVersion: 1, ObserverDeviceID: strangerDev, WrappedFDK: wrappedBlob, WrappedFDKSig: signWrap(strangerDev, 1, wrappedBlob),
	}); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("expected ErrValidation for stranger observer device, got %v", err)
	}
	if err := e2eeSvc.UploadLinkKey(ctx, patient, patientDev, linkID, model.UploadLinkKeyRequest{
		KeyVersion: 1, ObserverDeviceID: observerDev, WrappedFDK: wrappedBlob, WrappedFDKSig: signWrap(observerDev, 1, wrappedBlob),
	}); err != nil {
		t.Fatalf("UploadLinkKey failed: %v", err)
	}

	// VIEW_FULL: receives crypto bundle, item_secrets, active control ciphertext, and completed shared-notes visit.
	fullToday, err := obsSvc.Today(obsCtx, observer, patient, "")
	if err != nil {
		t.Fatalf("Today VIEW_FULL failed: %v", err)
	}
	if fullToday.LinkID != linkID || fullToday.Crypto == nil || len(fullToday.Crypto.WrappedKeys) != 1 {
		t.Fatalf("VIEW_FULL missing crypto bundle: %+v", fullToday.Crypto)
	}
	if !bytes.Equal(fullToday.ItemSecrets[itemID].EncryptedPayload, itemCT) {
		t.Fatalf("VIEW_FULL item ciphertext mismatch")
	}
	if len(fullToday.ControlVisits) != 2 {
		t.Fatalf("VIEW_FULL expected 2 control visits (1 active + 1 completed with shared notes), got %d", len(fullToday.ControlVisits))
	}
	foundNotes := false
	for _, cv := range fullToday.ControlVisits {
		if cv.ID == doneCtrlID && bytes.Equal(cv.EncryptedNotesPayload, notesCT) {
			foundNotes = true
		}
	}
	if !foundNotes {
		t.Fatalf("VIEW_FULL missing encrypted_notes_payload on shared completed control")
	}

	// Downgrade back to VIEW_BASIC -> family_link_keys must be purged.
	if err := linkSvc.SetLevel(ctx, patient, linkID, model.LevelViewBasic); err != nil {
		t.Fatalf("downgrade VIEW_BASIC failed: %v", err)
	}
	var count int64
	if err := tx.Model(&model.FamilyLinkKey{}).Where("link_id = ?", linkID).Count(&count).Error; err != nil {
		t.Fatalf("count family_link_keys failed: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected 0 family_link_keys after downgrade, got %d", count)
	}
}
