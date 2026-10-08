package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"fmt"
	"time"
)

type SyncService interface {
	Sync(ctx context.Context, patientID, deviceID string, req model.SyncRequest) (model.SyncResponse, error)
}

type syncService struct {
	repo repository.SyncRepository
}

func NewSyncService(repo repository.SyncRepository) SyncService {
	return &syncService{repo: repo}
}

// patientID dan deviceID WAJIB dari token (handler ambil dari CurrentUser), bukan dari body --
// pola sama dengan DeviceService.Register, mencegah IDOR.
func (s *syncService) Sync(ctx context.Context, patientID, deviceID string, req model.SyncRequest) (model.SyncResponse, error) {
	now := time.Now().UTC()
	if req.HorizonUntil.Before(now) {
		return model.SyncResponse{}, fmt.Errorf("%w: horizon_until tidak boleh di masa lalu", ErrValidation)
	}

	result, err := s.repo.Sync(ctx, repository.SyncInput{
		PatientID:    patientID,
		DeviceID:     deviceID,
		Now:          now,
		HorizonUntil: req.HorizonUntil,
		Items:        req.Items,
		Occurrences:  req.Occurrences,
	})
	if err != nil {
		return model.SyncResponse{}, err
	}

	rejected := result.Rejected
	if rejected == nil {
		rejected = []string{}
	}
	return model.SyncResponse{Accepted: result.Accepted, Rejected: rejected}, nil
}
