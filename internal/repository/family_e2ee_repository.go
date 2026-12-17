package repository

import (
	"app-kita/internal/model"
	"context"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FamilyE2EERepository mengelola penyimpanan kunci publik perangkat (Ed25519 + X25519) dan
// wrapped Family Data Key (FDK) per relasi keluarga & perangkat. Server tidak pernah melihat
// kunci privat maupun plaintext data medis.
type FamilyE2EERepository interface {
	SaveDeviceKeys(ctx context.Context, userID, deviceID, algo string, edPub, xPub, xSig []byte, now time.Time) (bool, error)
	FindDeviceByUser(ctx context.Context, userID, deviceID string) (*model.Device, error)
	ListKeyTargetsForPatient(ctx context.Context, patientID string) ([]model.FamilyKeyTarget, error)
	UpsertLinkKey(ctx context.Context, key *model.FamilyLinkKey) error
	DeleteKeysByLink(ctx context.Context, linkID string) error
	GetObservedCrypto(ctx context.Context, linkID, patientID, observerDeviceID string) (*model.ObservedCryptoBundle, error)
	ListItemSecrets(ctx context.Context, patientID string, itemIDs []string) (map[string]model.EncryptedItemSecret, error)
	ListRecentSharedCompletedControls(ctx context.Context, patientID string, since time.Time, limit int) ([]model.ControlVisit, error)
}

type familyE2EERepository struct {
	db *gorm.DB
}

func NewFamilyE2EERepository(db *gorm.DB) FamilyE2EERepository {
	return &familyE2EERepository{db: db}
}

func (r *familyE2EERepository) SaveDeviceKeys(
	ctx context.Context, userID, deviceID, algo string, edPub, xPub, xSig []byte, now time.Time,
) (bool, error) {
	tx := r.db.WithContext(ctx).Model(&model.Device{}).
		Where("id = ? AND user_id = ?", deviceID, userID).
		Updates(map[string]any{
			"key_algo":             algo,
			"ed25519_public_key":   edPub,
			"x25519_public_key":    xPub,
			"x25519_public_key_sig": xSig,
			"keys_updated_at":      now,
		})
	return tx.RowsAffected > 0, tx.Error
}

func (r *familyE2EERepository) FindDeviceByUser(ctx context.Context, userID, deviceID string) (*model.Device, error) {
	var d model.Device
	if err := r.db.WithContext(ctx).First(&d, "id = ? AND user_id = ?", deviceID, userID).Error; err != nil {
		return nil, err
	}
	return &d, nil
}

func (r *familyE2EERepository) ListKeyTargetsForPatient(ctx context.Context, patientID string) ([]model.FamilyKeyTarget, error) {
	type linkRow struct {
		LinkID          string
		ObserverID      string
		ObserverName    string
		PermissionLevel string
	}
	var links []linkRow
	if err := r.db.WithContext(ctx).Raw(`
		SELECT fl.id AS link_id, fl.observer_id, COALESCE(u.display_name, '') AS observer_name, fl.permission_level
		FROM family_links fl
		JOIN users u ON u.id = fl.observer_id
		WHERE fl.patient_id = ?
		  AND fl.status = ?
		  AND fl.permission_level IN (?, ?)
		  AND u.deleted_at IS NULL
		ORDER BY fl.created_at DESC
	`, patientID, model.LinkActive, model.LevelViewFull, model.LevelManageLimited).Scan(&links).Error; err != nil {
		return nil, err
	}
	if len(links) == 0 {
		return []model.FamilyKeyTarget{}, nil
	}

	observerIDs := make([]string, 0, len(links))
	linkIDs := make([]string, 0, len(links))
	for _, l := range links {
		observerIDs = append(observerIDs, l.ObserverID)
		linkIDs = append(linkIDs, l.LinkID)
	}

	var devices []model.Device
	if err := r.db.WithContext(ctx).
		Where("user_id IN ? AND key_algo = ? AND ed25519_public_key IS NOT NULL AND x25519_public_key IS NOT NULL AND x25519_public_key_sig IS NOT NULL",
			observerIDs, model.FamilyKeyAlgoV1).
		Order("is_active DESC, last_seen_at DESC").
		Find(&devices).Error; err != nil {
		return nil, err
	}

	var existingKeys []model.FamilyLinkKey
	if err := r.db.WithContext(ctx).
		Where("link_id IN ?", linkIDs).
		Order("key_version ASC").
		Find(&existingKeys).Error; err != nil {
		return nil, err
	}

	type keyPair struct {
		linkID   string
		deviceID string
	}
	versionsBy := map[keyPair][]int{}
	sendersBy := map[keyPair][]string{}
	for _, k := range existingKeys {
		kp := keyPair{linkID: k.LinkID, deviceID: k.ObserverDeviceID}
		versionsBy[kp] = append(versionsBy[kp], k.KeyVersion)
		sendersBy[kp] = append(sendersBy[kp], k.SenderDeviceID)
	}

	devsByUser := map[string][]model.Device{}
	for _, d := range devices {
		devsByUser[d.UserID] = append(devsByUser[d.UserID], d)
	}

	out := make([]model.FamilyKeyTarget, 0, len(links))
	for _, l := range links {
		userDevs := devsByUser[l.ObserverID]
		// Batasi 5 perangkat terbaru per observer agar respons tetap ringan.
		if len(userDevs) > 5 {
			userDevs = userDevs[:5]
		}
		targets := make([]model.ObserverDeviceKeyTarget, 0, len(userDevs))
		for _, d := range userDevs {
			kp := keyPair{linkID: l.LinkID, deviceID: d.ID}
			vers := versionsBy[kp]
			if vers == nil {
				vers = []int{}
			}
			sort.Ints(vers)
			algo := ""
			if d.KeyAlgo != nil {
				algo = *d.KeyAlgo
			}
			targets = append(targets, model.ObserverDeviceKeyTarget{
				DeviceID:         d.ID,
				DeviceName:       d.DeviceName,
				IsActive:         d.IsActive,
				KeyAlgo:          algo,
				Ed25519PublicKey: d.Ed25519PublicKey,
				X25519PublicKey:  d.X25519PublicKey,
				X25519KeySig:     d.X25519PublicKeySig,
				KeysUpdatedAt:    d.KeysUpdatedAt,
				WrappedVersions:  vers,
				SenderDeviceIDs:  sendersBy[kp],
			})
		}
		out = append(out, model.FamilyKeyTarget{
			LinkID:          l.LinkID,
			ObserverID:      l.ObserverID,
			ObserverName:    l.ObserverName,
			PermissionLevel: l.PermissionLevel,
			Devices:         targets,
		})
	}
	return out, nil
}

func (r *familyE2EERepository) UpsertLinkKey(ctx context.Context, key *model.FamilyLinkKey) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "link_id"},
			{Name: "observer_device_id"},
			{Name: "key_version"},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"sender_device_id", "wrapped_fdk", "wrapped_fdk_sig", "created_at",
		}),
	}).Create(key).Error
}

func (r *familyE2EERepository) DeleteKeysByLink(ctx context.Context, linkID string) error {
	return r.db.WithContext(ctx).Where("link_id = ?", linkID).Delete(&model.FamilyLinkKey{}).Error
}

func (r *familyE2EERepository) GetObservedCrypto(
	ctx context.Context, linkID, patientID, observerDeviceID string,
) (*model.ObservedCryptoBundle, error) {
	bundle := &model.ObservedCryptoBundle{
		KeyAlgo: model.FamilyKeyAlgoV1,
	}

	var patientDev model.Device
	if err := r.db.WithContext(ctx).
		Select("ed25519_public_key", "key_algo").
		Where("user_id = ? AND is_active = true AND ed25519_public_key IS NOT NULL", patientID).
		Order("last_seen_at DESC").
		First(&patientDev).Error; err == nil && len(patientDev.Ed25519PublicKey) == model.Ed25519PublicKeyBytes {
		bundle.PatientHasKeys = true
		bundle.PatientEd25519Pub = patientDev.Ed25519PublicKey
	}

	if observerDeviceID != "" {
		type row struct {
			KeyVersion       int
			SenderDeviceID   string
			SenderEd25519Pub []byte
			WrappedFDK       []byte
			WrappedFDKSig    []byte
		}
		var rows []row
		if err := r.db.WithContext(ctx).Raw(`
			SELECT k.key_version, k.sender_device_id, d.ed25519_public_key AS sender_ed25519_pub,
			       k.wrapped_fdk, k.wrapped_fdk_sig
			FROM family_link_keys k
			JOIN devices d ON d.id = k.sender_device_id
			WHERE k.link_id = ? AND k.observer_device_id = ?
			ORDER BY k.key_version ASC
		`, linkID, observerDeviceID).Scan(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			bundle.WrappedKeys = make(map[int]model.WrappedKeyEntry, len(rows))
			for _, rw := range rows {
				bundle.WrappedKeys[rw.KeyVersion] = model.WrappedKeyEntry{
					SenderDeviceID:   rw.SenderDeviceID,
					SenderEd25519Pub: rw.SenderEd25519Pub,
					WrappedFDK:       rw.WrappedFDK,
					WrappedFDKSig:    rw.WrappedFDKSig,
				}
			}
		}
	}

	if !bundle.PatientHasKeys && len(bundle.WrappedKeys) == 0 {
		return nil, nil
	}
	return bundle, nil
}

func (r *familyE2EERepository) ListItemSecrets(
	ctx context.Context, patientID string, itemIDs []string,
) (map[string]model.EncryptedItemSecret, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	type row struct {
		ID               string
		KeyVersion       int
		EncryptedPayload []byte
	}
	var rows []row
	if err := r.db.WithContext(ctx).Raw(`
		SELECT id, key_version, encrypted_payload
		FROM shared_items
		WHERE patient_id = ? AND id IN ? AND key_version IS NOT NULL AND encrypted_payload IS NOT NULL
	`, patientID, itemIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make(map[string]model.EncryptedItemSecret, len(rows))
	for _, rw := range rows {
		out[rw.ID] = model.EncryptedItemSecret{
			KeyVersion:       rw.KeyVersion,
			EncryptedPayload: rw.EncryptedPayload,
		}
	}
	return out, nil
}

func (r *familyE2EERepository) ListRecentSharedCompletedControls(
	ctx context.Context, patientID string, since time.Time, limit int,
) ([]model.ControlVisit, error) {
	if limit <= 0 {
		limit = 5
	}
	var rows []model.ControlVisit
	err := r.db.WithContext(ctx).
		Where("patient_id = ? AND deleted_at IS NULL AND notify_observer = true AND status = ? AND encrypted_notes_payload IS NOT NULL AND updated_at >= ?",
			patientID, model.ControlCompleted, since).
		Order("updated_at DESC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}
