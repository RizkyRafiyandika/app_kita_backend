package service

import (
	"app-kita/internal/cache"
	"app-kita/internal/model"
	"context"
	"strconv"
	"time"
)

const (
	familyOverviewCacheTTL  = 30 * time.Second
	observedHistoryCacheTTL = 60 * time.Second
	cacheLoadTimeout        = 15 * time.Second
)

// cachedObservedService membungkus ObservedService dengan pola Cache-Aside berbasis Redis +
// versioned namespace (O(1) invalidation) serta cache.Flight (singleflight anti-stampede).
// Jika store == nil atau Redis sedang gangguan, otomatis jatuh ke Postgres (fail-open).
type cachedObservedService struct {
	base   ObservedService
	store  cache.Store
	flight *cache.Flight
}

func NewCachedObservedService(base ObservedService, store cache.Store) ObservedService {
	if store == nil {
		return base
	}
	return &cachedObservedService{
		base:   base,
		store:  store,
		flight: cache.NewFlight(store, cacheLoadTimeout),
	}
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
	return cache.FetchJSON(ctx, c.flight, key, observedHistoryCacheTTL, "observed history", func(sfCtx context.Context) (*ObservedHistory, error) {
		return c.base.History(sfCtx, observerID, patientID, days)
	})
}

func (c *cachedObservedService) Overview(ctx context.Context, userID string) (*FamilyOverview, error) {
	ver := c.store.Version(ctx, cache.FamilyUserVersionKey(userID))
	devID := CallerDeviceID(ctx)
	key := "fam:ov:" + userID + ":d" + devID + ":v" + ver
	return cache.FetchJSON(ctx, c.flight, key, familyOverviewCacheTTL, "family overview", func(sfCtx context.Context) (*FamilyOverview, error) {
		return c.base.Overview(WithCallerDeviceID(sfCtx, devID), userID)
	})
}

func (c *cachedObservedService) MarkAlertsRead(ctx context.Context, userID string) (time.Time, error) {
	at, err := c.base.MarkAlertsRead(ctx, userID)
	if err == nil {
		c.store.BumpVersion(ctx, cache.FamilyUserVersionKey(userID))
	}
	return at, err
}

func (c *cachedObservedService) SetOfflineMute(ctx context.Context, observerID, patientID string, muted bool) (bool, error) {
	res, err := c.base.SetOfflineMute(ctx, observerID, patientID, muted)
	if err == nil {
		c.store.BumpVersion(ctx, cache.FamilyUserVersionKey(observerID))
	}
	return res, err
}
