package ratelimit

import (
	"context"
	"math"
	"sync"
	"time"
)

type memoryLimiter struct {
	mu      sync.Mutex
	buckets map[string]*memoryBucket
	now     func() time.Time
}

type memoryBucket struct {
	tokens   float64
	ts       time.Time
	lastSeen time.Time
}

func NewMemory() *memoryLimiter {
	return &memoryLimiter{
		buckets: make(map[string]*memoryBucket),
		now:     time.Now,
	}
}

func (m *memoryLimiter) refillLocked(key string, rule Rule, now time.Time) *memoryBucket {
	b, ok := m.buckets[key]
	if !ok {
		// Ember baru dimulai PENUH (konvensi token bucket standar).
		b = &memoryBucket{tokens: rule.Capacity, ts: now}
		m.buckets[key] = b
	} else {
		elapsed := now.Sub(b.ts).Seconds()
		if elapsed > 0 {
			b.tokens = math.Min(rule.Capacity, b.tokens+elapsed*rule.RefillPerSecond)
			b.ts = now
		}
	}
	b.lastSeen = now
	return b
}

func (m *memoryLimiter) Allow(_ context.Context, key string, rule Rule) (Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	b := m.refillLocked(key, rule, now)

	if b.tokens >= 1 {
		b.tokens -= 1
		return Decision{Allowed: true, Remaining: int(math.Floor(b.tokens))}, nil
	}

	// Belum cukup token: hitung berapa lama lagi sampai terkumpul 1.
	var retryAfter time.Duration
	if rule.RefillPerSecond > 0 {
		need := 1 - b.tokens
		retryAfter = time.Duration(need / rule.RefillPerSecond * float64(time.Second))
	}
	return Decision{Allowed: false, RetryAfter: retryAfter, Remaining: 0}, nil
}

func (m *memoryLimiter) Refund(_ context.Context, key string, rule Rule) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	b := m.refillLocked(key, rule, now)
	b.tokens = math.Min(rule.Capacity, b.tokens+1)
}

// gc memangkas ember yang menganggur lebih lama dari idleTTL.
func (m *memoryLimiter) gc(idleTTL time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := m.now().Add(-idleTTL)
	for k, b := range m.buckets {
		if b.lastSeen.Before(cutoff) {
			delete(m.buckets, k)
		}
	}
}

// StartGC menjalankan pemangkasan berkala sampai ctx dibatalkan. Panggil sekali saat start.
// every/idleTTL nol memakai default wajar (10 menit / 30 menit).
func (m *memoryLimiter) StartGC(ctx context.Context, every, idleTTL time.Duration) {
	if every <= 0 {
		every = 10 * time.Minute
	}
	if idleTTL <= 0 {
		idleTTL = 30 * time.Minute
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.gc(idleTTL)
			}
		}
	}()
}
