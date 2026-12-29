package service

import (
	"app-kita/internal/model"
	"app-kita/internal/notifier"
	"app-kita/internal/repository"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

var (
	ErrBackupNotFound        = errors.New("cadangan terenkripsi belum tersedia")
	ErrGuardianNotReady      = errors.New("keluarga ini belum memegang salinan kunci cadangan")
	ErrRecoveryNotFound      = errors.New("permintaan pemulihan tidak ditemukan")
	ErrRecoveryAlreadyClosed = errors.New("permintaan pemulihan sudah diproses atau kedaluwarsa")
)

const backupRecoveryTTL = 24 * time.Hour

type BackupService interface {
	PutVault(ctx context.Context, userID, deviceID string, req model.PutBackupVaultRequest) (*model.BackupVaultMeta, error)
	GetMeta(ctx context.Context, userID string) (*model.BackupVaultMeta, error)
	DownloadVault(ctx context.Context, userID string) (*model.BackupVaultDownload, error)
	DeleteVault(ctx context.Context, userID string) error

	UploadGuardianKey(ctx context.Context, patientID, senderDeviceID string, req model.UploadGuardianKeyRequest) error
	CreateRecoveryRequest(ctx context.Context, userID, requesterDeviceID, linkID string) (*model.OutgoingRecoveryRequestView, error)
	ListIncomingRecoveryRequests(ctx context.Context, guardianUserID, guardianDeviceID string) ([]model.IncomingRecoveryRequestView, error)
	ApproveRecoveryRequest(ctx context.Context, guardianUserID, guardianDeviceID, requestID string, req model.ApproveRecoveryRequestBody) error
	RejectRecoveryRequest(ctx context.Context, guardianUserID, requestID string) error
	ListOutgoingRecoveryRequests(ctx context.Context, userID, requesterDeviceID string) ([]model.OutgoingRecoveryRequestView, error)
}

type backupService struct {
	repo  repository.BackupRepository
	links repository.FamilyLinkRepository
	e2ee  repository.FamilyE2EERepository
	users repository.UserRepository
	now   func() time.Time
}

func NewBackupService(
	repo repository.BackupRepository,
	links repository.FamilyLinkRepository,
	e2ee repository.FamilyE2EERepository,
	users repository.UserRepository,
) BackupService {
	return &backupService{
		repo:  repo,
		links: links,
		e2ee:  e2ee,
		users: users,
		now:   func() time.Time { return time.Now().UTC() },
	}
}

func (s *backupService) PutVault(ctx context.Context, userID, deviceID string, req model.PutBackupVaultRequest) (*model.BackupVaultMeta, error) {
	if req.FormatVersion < 1 || req.FormatVersion > 100 {
		req.FormatVersion = 1
	}
	if req.KeyVersion < 1 || req.KeyVersion > 1_000_000 {
		return nil, fmt.Errorf("%w: key_version harus >= 1", ErrValidation)
	}
	if len(req.EncryptedPayload) == 0 {
		return nil, fmt.Errorf("%w: encrypted_payload tidak boleh kosong", ErrValidation)
	}
	if len(req.EncryptedPayload) > model.MaxBackupVaultBytes {
		return nil, fmt.Errorf("%w: ukuran cadangan maksimal %d byte", ErrValidation, model.MaxBackupVaultBytes)
	}
	if req.ItemCount < 0 || req.ControlCount < 0 {
		return nil, fmt.Errorf("%w: item_count dan control_count tidak boleh negatif", ErrValidation)
	}

	dev, err := s.e2ee.FindDeviceByUser(ctx, userID, deviceID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDeviceNotRegistered
		}
		return nil, err
	}
	if !dev.IsActive {
		return nil, ErrDeviceInactive
	}

	now := s.now()
	src := deviceID
	vault := &model.UserBackupVault{
		UserID:           userID,
		FormatVersion:    req.FormatVersion,
		KeyVersion:       req.KeyVersion,
		EncryptedPayload: req.EncryptedPayload,
		ItemCount:        req.ItemCount,
		ControlCount:     req.ControlCount,
		SourceDeviceID:   &src,
		UpdatedAt:        now,
	}
	if err := s.repo.UpsertVault(ctx, vault); err != nil {
		return nil, err
	}
	return s.GetMeta(ctx, userID)
}

func (s *backupService) GetMeta(ctx context.Context, userID string) (*model.BackupVaultMeta, error) {
	vault, err := s.repo.FindVault(ctx, userID)
	if err != nil {
		return nil, err
	}
	if vault == nil {
		return &model.BackupVaultMeta{Exists: false, Guardians: []model.BackupGuardianSummary{}}, nil
	}
	guardians, err := s.repo.ListGuardianSummaries(ctx, userID, vault.KeyVersion)
	if err != nil {
		return nil, err
	}
	updated := vault.UpdatedAt
	return &model.BackupVaultMeta{
		Exists:        true,
		FormatVersion: vault.FormatVersion,
		KeyVersion:    vault.KeyVersion,
		ItemCount:     vault.ItemCount,
		ControlCount:  vault.ControlCount,
		UpdatedAt:     &updated,
		Guardians:     guardians,
	}, nil
}

func (s *backupService) DownloadVault(ctx context.Context, userID string) (*model.BackupVaultDownload, error) {
	vault, err := s.repo.FindVault(ctx, userID)
	if err != nil {
		return nil, err
	}
	if vault == nil {
		return nil, ErrBackupNotFound
	}
	return &model.BackupVaultDownload{
		FormatVersion:    vault.FormatVersion,
		KeyVersion:       vault.KeyVersion,
		EncryptedPayload: vault.EncryptedPayload,
		ItemCount:        vault.ItemCount,
		ControlCount:     vault.ControlCount,
		UpdatedAt:        vault.UpdatedAt,
	}, nil
}

func (s *backupService) DeleteVault(ctx context.Context, userID string) error {
	return s.repo.DeleteVault(ctx, userID)
}

func (s *backupService) UploadGuardianKey(ctx context.Context, patientID, senderDeviceID string, req model.UploadGuardianKeyRequest) error {
	if !isUUID(req.LinkID) {
		return fmt.Errorf("%w: link_id harus UUID", ErrValidation)
	}
	if !isUUID(req.ObserverDeviceID) {
		return fmt.Errorf("%w: observer_device_id harus UUID", ErrValidation)
	}
	if req.KeyVersion < 1 || req.KeyVersion > 1_000_000 {
		return fmt.Errorf("%w: key_version harus >= 1", ErrValidation)
	}
	if len(req.WrappedBackupKey) < 48 || len(req.WrappedBackupKey) > 256 {
		return fmt.Errorf("%w: ukuran wrapped_backup_key tidak valid (48-256 byte)", ErrValidation)
	}
	if len(req.WrappedBackupKeySig) != model.Ed25519SignatureBytes {
		return fmt.Errorf("%w: wrapped_backup_key_sig harus %d byte", ErrValidation, model.Ed25519SignatureBytes)
	}

	link, err := s.links.FindByID(ctx, req.LinkID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrLinkNotFound
		}
		return err
	}
	if link.PatientID != patientID {
		return ErrLinkNotFound
	}
	if link.Status != model.LinkActive || link.ObserverID == nil {
		return ErrLinkWrongState
	}
	if link.PermissionLevel == model.LevelViewBasic {
		return ErrKeyLevelForbidden
	}

	senderDev, err := s.e2ee.FindDeviceByUser(ctx, patientID, senderDeviceID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDeviceNotRegistered
		}
		return err
	}
	if len(senderDev.Ed25519PublicKey) != model.Ed25519PublicKeyBytes {
		return fmt.Errorf("%w: perangkat pengirim belum mendaftarkan kunci publik Ed25519", ErrValidation)
	}

	if _, err := s.e2ee.FindDeviceByUser(ctx, *link.ObserverID, req.ObserverDeviceID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: observer_device_id tidak ditemukan untuk keluarga ini", ErrValidation)
		}
		return err
	}

	src := senderDeviceID
	return s.repo.UpsertGuardianKey(ctx, &model.BackupRecoveryGuardian{
		LinkID:              req.LinkID,
		ObserverDeviceID:    req.ObserverDeviceID,
		KeyVersion:          req.KeyVersion,
		SenderDeviceID:      &src,
		WrappedBackupKey:    req.WrappedBackupKey,
		WrappedBackupKeySig: req.WrappedBackupKeySig,
		UpdatedAt:           s.now(),
	})
}

func (s *backupService) CreateRecoveryRequest(
	ctx context.Context, userID, requesterDeviceID, linkID string,
) (*model.OutgoingRecoveryRequestView, error) {
	if !isUUID(linkID) {
		return nil, fmt.Errorf("%w: link_id harus UUID", ErrValidation)
	}
	vault, err := s.repo.FindVault(ctx, userID)
	if err != nil {
		return nil, err
	}
	if vault == nil {
		return nil, ErrBackupNotFound
	}

	reqDev, err := s.e2ee.FindDeviceByUser(ctx, userID, requesterDeviceID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDeviceNotRegistered
		}
		return nil, err
	}
	if len(reqDev.X25519PublicKey) != model.X25519PublicKeyBytes || len(reqDev.Ed25519PublicKey) != model.Ed25519PublicKeyBytes {
		return nil, fmt.Errorf("%w: HP baru belum mendaftarkan kunci E2EE", ErrValidation)
	}

	link, err := s.links.FindByID(ctx, linkID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrLinkNotFound
		}
		return nil, err
	}
	if link.PatientID != userID {
		return nil, ErrLinkNotFound
	}
	if link.Status != model.LinkActive || link.ObserverID == nil {
		return nil, ErrLinkWrongState
	}

	ready, err := s.repo.HasGuardianKeyForLink(ctx, linkID, vault.KeyVersion)
	if err != nil {
		return nil, err
	}
	if !ready {
		return nil, ErrGuardianNotReady
	}

	now := s.now()
	existing, err := s.repo.FindActivePendingRecovery(ctx, userID, requesterDeviceID, linkID, now)
	if err != nil {
		return nil, err
	}
	reqID := ""
	if existing != nil {
		reqID = existing.ID
	} else {
		reqID = newID()
		rec := &model.BackupRecoveryRequest{
			ID:                reqID,
			UserID:            userID,
			RequesterDeviceID: requesterDeviceID,
			LinkID:            linkID,
			GuardianUserID:    *link.ObserverID,
			KeyVersion:        vault.KeyVersion,
			Status:            model.RecoveryStatusPending,
			ExpiresAt:         now.Add(backupRecoveryTTL),
			CreatedAt:         now,
		}
		if err := s.repo.CreateRecoveryRequest(ctx, rec); err != nil {
			return nil, err
		}

		patientName := "keluarga kamu"
		if name, err := s.users.DisplayName(ctx, userID); err == nil && strings.TrimSpace(name) != "" {
			patientName = strings.TrimSpace(name)
		}
		msg := notifier.Render(ctx, model.TplBackupRecoveryRequest, notifier.Vars{
			"patient_name": patientName,
		})
		_ = s.repo.EnqueueOutbox(ctx, &model.NotificationOutbox{
			ID:           newID(),
			TargetUserID: *link.ObserverID,
			DedupeKey:    "backup_recovery_req:" + reqID,
			Payload: model.NotifPayload{
				Title: msg.Title,
				Body:  msg.Body,
				Data: notifier.WithTemplateDialog(msg, map[string]string{
					"type":                  model.NotifBackupRecoveryRequest,
					"recovery_request_id":   reqID,
					"patient_id":            userID,
					notifier.DataKeyRefresh: "family",
					notifier.DataKeyChannel: model.AndroidChannelFamilyAlert,
					notifier.DataKeyRoute:   notifier.RouteFamilyManage,
				}),
				TTLSeconds: int(backupRecoveryTTL / time.Second),
			},
		})
		notifier.WakeOutbox()
	}

	list, err := s.repo.ListOutgoingRecoveryRequests(ctx, userID, requesterDeviceID, now)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == reqID {
			return &list[i], nil
		}
	}
	return nil, ErrRecoveryNotFound
}

func (s *backupService) ListIncomingRecoveryRequests(
	ctx context.Context, guardianUserID, guardianDeviceID string,
) ([]model.IncomingRecoveryRequestView, error) {
	return s.repo.ListIncomingRecoveryRequests(ctx, guardianUserID, guardianDeviceID, s.now())
}

func (s *backupService) ApproveRecoveryRequest(
	ctx context.Context, guardianUserID, guardianDeviceID, requestID string, req model.ApproveRecoveryRequestBody,
) error {
	if !isUUID(requestID) {
		return ErrRecoveryNotFound
	}
	if len(req.RewrappedBackupKey) < 48 || len(req.RewrappedBackupKey) > 256 {
		return fmt.Errorf("%w: ukuran rewrapped_backup_key tidak valid (48-256 byte)", ErrValidation)
	}
	if len(req.RewrappedBackupKeySig) != model.Ed25519SignatureBytes {
		return fmt.Errorf("%w: rewrapped_backup_key_sig harus %d byte", ErrValidation, model.Ed25519SignatureBytes)
	}

	rec, err := s.repo.FindRecoveryRequestByID(ctx, requestID)
	if err != nil {
		return err
	}
	if rec == nil || rec.GuardianUserID != guardianUserID {
		return ErrRecoveryNotFound
	}
	now := s.now()
	if rec.Status != model.RecoveryStatusPending || !now.Before(rec.ExpiresAt) {
		return ErrRecoveryAlreadyClosed
	}

	gDev, err := s.e2ee.FindDeviceByUser(ctx, guardianUserID, guardianDeviceID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDeviceNotRegistered
		}
		return err
	}
	if len(gDev.Ed25519PublicKey) != model.Ed25519PublicKeyBytes {
		return fmt.Errorf("%w: perangkat pemulih belum mendaftarkan kunci Ed25519", ErrValidation)
	}

	gDevID := guardianDeviceID
	if err := s.repo.ResolveRecoveryRequest(ctx, requestID, model.RecoveryStatusApproved, &gDevID, req.RewrappedBackupKey, req.RewrappedBackupKeySig, now); err != nil {
		return err
	}

	guardianName := "Keluarga kamu"
	if name, err := s.users.DisplayName(ctx, guardianUserID); err == nil && strings.TrimSpace(name) != "" {
		guardianName = strings.TrimSpace(name)
	}
	msg := notifier.Render(ctx, model.TplBackupRecoveryApproved, notifier.Vars{
		"guardian_name": guardianName,
	})
	targetDev := rec.RequesterDeviceID
	_ = s.repo.EnqueueOutbox(ctx, &model.NotificationOutbox{
		ID:             newID(),
		TargetUserID:   rec.UserID,
		TargetDeviceID: &targetDev,
		DedupeKey:      "backup_recovery_ok:" + requestID,
		Payload: model.NotifPayload{
			Title: msg.Title,
			Body:  msg.Body,
			Data: notifier.WithTemplateDialog(msg, map[string]string{
				"type":                  model.NotifBackupRecoveryApproved,
				"recovery_request_id":   requestID,
				notifier.DataKeyRefresh: "backup_recovery",
				notifier.DataKeyChannel: model.AndroidChannelFamilyAlert,
				notifier.DataKeyRoute:   notifier.RouteHome,
			}),
			TTLSeconds: int(backupRecoveryTTL / time.Second),
		},
	})
	notifier.WakeOutbox()
	return nil
}

func (s *backupService) RejectRecoveryRequest(ctx context.Context, guardianUserID, requestID string) error {
	if !isUUID(requestID) {
		return ErrRecoveryNotFound
	}
	rec, err := s.repo.FindRecoveryRequestByID(ctx, requestID)
	if err != nil {
		return err
	}
	if rec == nil || rec.GuardianUserID != guardianUserID {
		return ErrRecoveryNotFound
	}
	now := s.now()
	if rec.Status != model.RecoveryStatusPending || !now.Before(rec.ExpiresAt) {
		return ErrRecoveryAlreadyClosed
	}
	return s.repo.ResolveRecoveryRequest(ctx, requestID, model.RecoveryStatusRejected, nil, nil, nil, now)
}

func (s *backupService) ListOutgoingRecoveryRequests(
	ctx context.Context, userID, requesterDeviceID string,
) ([]model.OutgoingRecoveryRequestView, error) {
	return s.repo.ListOutgoingRecoveryRequests(ctx, userID, requesterDeviceID, s.now())
}
