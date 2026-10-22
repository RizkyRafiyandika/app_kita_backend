package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"time"
)

type MetricsService interface {
	// Product: metrik Fase 2 (§17) untuk periode days hari terakhir.
	Product(ctx context.Context, days int) (*model.ProductMetrics, error)
}

type metricsService struct {
	repo repository.MetricsRepository
	now  func() time.Time
}

func NewMetricsService(repo repository.MetricsRepository) MetricsService {
	return &metricsService{repo: repo, now: func() time.Time { return time.Now().UTC() }}
}

func (s *metricsService) Product(ctx context.Context, days int) (*model.ProductMetrics, error) {
	now := s.now()
	return s.repo.ProductMetrics(ctx, now.AddDate(0, 0, -days), now)
}
