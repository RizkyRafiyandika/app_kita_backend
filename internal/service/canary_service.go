package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// onTimeThreshold: kenari dianggap "tepat waktu" kalau |drift| <= ini (§17: ±2 menit).
const onTimeThreshold = 2 * time.Minute

type CanaryService interface {
	Ingest(ctx context.Context, userID string, req model.CanaryPingRequest) error
	// Reliability mengagregasi keandalan kenari per merek sejak `since`.
	Reliability(ctx context.Context, since time.Time) ([]model.ReliabilityBucket, error)
}

type canaryService struct {
	repo repository.CanaryRepository
	now  func() time.Time
}

func NewCanaryService(repo repository.CanaryRepository) CanaryService {
	return &canaryService{repo: repo, now: func() time.Time { return time.Now().UTC() }}
}

func (s *canaryService) Ingest(ctx context.Context, userID string, req model.CanaryPingRequest) error {
	id, err := uuid.Parse(strings.TrimSpace(req.ID))
	if err != nil {
		return fmt.Errorf("%w: id harus UUID", ErrValidation)
	}
	if req.ScheduledAt.IsZero() {
		return fmt.Errorf("%w: scheduled_at wajib diisi", ErrValidation)
	}

	ping := &model.CanaryPing{
		ID:             id.String(),
		UserID:         userID,
		ScheduledAt:    req.ScheduledAt.UTC(),
		Manufacturer:   normalizeTag(req.Manufacturer),
		AndroidVersion: normalizeTag(req.AndroidVersion),
		AppVersion:     normalizeTag(req.AppVersion),
	}
	if req.FiredAt != nil && !req.FiredAt.IsZero() {
		fired := req.FiredAt.UTC()
		drift := fired.Sub(ping.ScheduledAt).Milliseconds()
		ping.FiredAt, ping.DriftMs = &fired, &drift
	} else if ping.ScheduledAt.After(s.now()) {
		// Laporan "terlewat" untuk kenari yang belum waktunya hampir pasti bug klien.
		return fmt.Errorf("%w: kenari belum jatuh tempo, belum bisa dilaporkan terlewat", ErrValidation)
	}
	return s.repo.Upsert(ctx, ping)
}

func (s *canaryService) Reliability(ctx context.Context, since time.Time) ([]model.ReliabilityBucket, error) {
	return s.repo.AggregateByManufacturer(ctx, since, onTimeThreshold.Milliseconds())
}

// normalizeTag merapikan label merek/versi: trim, lowercase, dan "unknown" kalau kosong supaya
// agregasi tidak terpecah oleh variasi kapital/spasi.
func normalizeTag(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "unknown"
	}
	return s
}
