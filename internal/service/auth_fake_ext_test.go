package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"sort"
	"time"

	"gorm.io/gorm"
)

// Metode fakeAuthRepo untuk pindah HP, ganti password, dan grace window refresh.

func (f *fakeAuthRepo) FindDeviceByID(_ context.Context, id string) (*model.Device, error) {
	if d, ok := f.devices[id]; ok {
		c := *d
		return &c, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) DeactivateDevice(_ context.Context, id string) error {
	if d, ok := f.devices[id]; ok {
		d.IsActive = false
	}
	return nil
}

func (f *fakeAuthRepo) UpdatePasswordHash(_ context.Context, userID, hash string) error {
	f.users[userID].PasswordHash = hash
	return nil
}

func (f *fakeAuthRepo) RevokeOtherUserSessions(_ context.Context, userID, except, reason string, now time.Time) error {
	f.revokeWhere(func(s *model.Session) bool { return s.UserID == userID && s.ID != except }, reason, now)
	return nil
}

func (f *fakeAuthRepo) OtherSessionDeviceIDs(_ context.Context, userID, except string) ([]string, error) {
	var ids []string
	for _, s := range f.sessions {
		if s.UserID == userID && s.ID != except && s.RevokedAt == nil {
			ids = append(ids, s.DeviceID)
		}
	}
	return ids, nil
}

func (f *fakeAuthRepo) FindUnusedChild(_ context.Context, parentID string) (*model.RefreshToken, error) {
	for _, rt := range f.refresh {
		if rt.ParentID != nil && *rt.ParentID == parentID && rt.UsedAt == nil {
			c := *rt
			return &c, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) CreateTransfer(_ context.Context, t *model.DeviceTransfer) error {
	if t.Status == model.TransferPending {
		for _, x := range f.transfers {
			// Meniru idx_device_transfers_one_pending.
			if x.UserID == t.UserID && x.Status == model.TransferPending {
				return gorm.ErrDuplicatedKey
			}
		}
	}
	c := *t
	f.transfers[t.ID] = &c
	return nil
}

func (f *fakeAuthRepo) FindTransferForUpdate(_ context.Context, id string) (*model.DeviceTransfer, error) {
	if t, ok := f.transfers[id]; ok {
		c := *t
		return &c, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) FindPendingTransferForUpdate(_ context.Context, userID string) (*model.DeviceTransfer, error) {
	for _, t := range f.transfers {
		if t.UserID == userID && t.Status == model.TransferPending {
			c := *t
			return &c, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) FindPendingIncomingForUpdate(_ context.Context, fromDeviceID string) (*model.DeviceTransfer, error) {
	for _, t := range f.transfers {
		if t.FromDeviceID == fromDeviceID && t.Status == model.TransferPending {
			c := *t
			return &c, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) ResolveTransfer(_ context.Context, id, status string, now time.Time) error {
	at := now
	f.transfers[id].Status, f.transfers[id].ResolvedAt = status, &at
	return nil
}

func (f *fakeAuthRepo) DueTransferIDs(_ context.Context, now time.Time, limit int) ([]string, error) {
	var ids []string
	for _, t := range f.transfers {
		if t.Status == model.TransferPending && !now.Before(t.AutoApproveAt) {
			ids = append(ids, t.ID)
		}
	}
	sort.Strings(ids)
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

func (f *fakeAuthRepo) EnqueueOutbox(_ context.Context, item *model.NotificationOutbox) error {
	for _, x := range f.outbox {
		if x.DedupeKey == item.DedupeKey {
			return nil
		}
	}
	c := *item
	f.outbox = append(f.outbox, &c)
	return nil
}

func (f *fakeAuthRepo) SetTransferPublicKey(_ context.Context, id, publicKey string) error {
	k := publicKey
	f.transfers[id].RecipientPublicKey = &k
	return nil
}

func (f *fakeAuthRepo) SaveTransferPackage(_ context.Context, transferID string, payload []byte, now time.Time) error {
	f.packages[transferID] = &model.DeviceTransferPackage{TransferID: transferID, Payload: payload, CreatedAt: now}
	return nil
}

func (f *fakeAuthRepo) FindTransferPackage(_ context.Context, transferID string) ([]byte, error) {
	if p, ok := f.packages[transferID]; ok {
		return p.Payload, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) HasTransferPackage(_ context.Context, transferID string) (bool, error) {
	_, ok := f.packages[transferID]
	return ok, nil
}

func (f *fakeAuthRepo) DeleteTransferPackage(_ context.Context, transferID string) error {
	delete(f.packages, transferID)
	return nil
}

func (f *fakeAuthRepo) DeleteTransferPackagesBefore(_ context.Context, before time.Time) (int64, error) {
	var n int64
	for id, p := range f.packages {
		if p.CreatedAt.Before(before) {
			delete(f.packages, id)
			n++
		}
	}
	return n, nil
}

func (f *fakeAuthRepo) PrunePatientPlansOnEmptyTransfer(_ context.Context, _ string, _ time.Time) (bool, []repository.DismissedOccurrence, error) {
	return false, nil, nil
}

func (f *fakeAuthRepo) FindActiveObserverIDsForPatient(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (f *fakeAuthRepo) DeleteExpiredRefreshTokensBefore(_ context.Context, before time.Time) (int64, error) {
	var n int64
	for k, rt := range f.refresh {
		if rt.ExpiresAt.Before(before) {
			delete(f.refresh, k)
			n++
		}
	}
	return n, nil
}

func (f *fakeAuthRepo) DeleteResolvedTransfersBefore(_ context.Context, before time.Time) (int64, error) {
	var n int64
	for id, t := range f.transfers {
		if t.Status != model.TransferPending && t.ResolvedAt != nil && t.ResolvedAt.Before(before) {
			delete(f.transfers, id)
			delete(f.packages, id)
			n++
		}
	}
	return n, nil
}
