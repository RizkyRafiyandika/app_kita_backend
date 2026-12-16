package service

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"time"
)

const (
	familyOverviewCacheTTL  = 30 * time.Second
	observedHistoryCacheTTL = 60 * time.Second
)

// cachedObservedService membungkus ObservedService dengan pola Cache-Aside berbasis Redis +
// versioned namespace (O(1) invalidation). Jika store == nil atau Redis sedang gangguan, otomatis
// jatuh ke query Postgres seperti biasa (fail-open).
type cachedObservedService struct {
	base  ObservedService
	store cache.Store
}

func NewCachedObservedService(base ObservedService, store cache.Store) ObservedService {
	if store == nil {
		return base
	}
	return &cachedObservedService{base: base, store: store}
}

func (c *cachedObservedService) List(ctx context.Context, observerID string) ([]model.ObservedPatientView, error) {
	return c.base.List(ctx, observerID)
}

func (c *cachedObservedService) Today(ctx context.Context, observerID, patientID, dateQuery string) (*ObservedToday, error) {
	// Today mencatat last_viewed_at sebagai jejak audit (§M8), jadi selalu langsung ke base.
	return c.base.Today(ctx, observerID, patientID, dateQuery)
}

func (c *cachedObservedService) History(ctx context.Context, observerID, patientID string, days int) (*ObservedHistory, error) {
	patVer := c.store.Version(ctx, cache.FamilyPatientVersionKey(patientID))
	key := "obs:hist:" + patientID + ":v" + patVer + ":" + observerID + ":" + strconv.Itoa(days)
	if raw, ok := c.store.Get(ctx, key); ok {
		var out ObservedHistory
		if err := json.Unmarshal(raw, &out); err == nil {
			return &out, nil
		}
		slog.Warn("cache: unmarshal observed history gagal, fallback ke DB", "key", key)
	}

	res, err := c.base.History(ctx, observerID, patientID, days)
	if err != nil {
		return nil, err
	}
	if raw, err := json.Marshal(res); err == nil {
		c.store.Set(ctx, key, raw, observedHistoryCacheTTL)
	}
	return res, nil
}

func (c *cachedObservedService) Overview(ctx context.Context, userID string) (*FamilyOverview, error) {
	ver := c.store.Version(ctx, cache.FamilyUserVersionKey(userID))
	key := "fam:ov:" + userID + ":v" + ver
	if raw, ok := c.store.Get(ctx, key); ok {
		var out FamilyOverview
		if err := json.Unmarshal(raw, &out); err == nil {
			return &out, nil
		}
		slog.Warn("cache: unmarshal family overview gagal, fallback ke DB", "key", key)
	}

	res, err := c.base.Overview(ctx, userID)
	if err != nil {
		return nil, err
	}
	if raw, err := json.Marshal(res); err == nil {
		c.store.Set(ctx, key, raw, familyOverviewCacheTTL)
	}
	return res, nil
}

func (c *cachedObservedService) MarkAlertsRead(ctx context.Context, userID string) (time.Time, error) {
	at, err := c.base.MarkAlertsRead(ctx, userID)
	if err == nil {
		c.store.BumpVersion(ctx, cache.FamilyUserVersionKey(userID))
	}
	return at, err
}
