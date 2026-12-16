package cache

import (
	"context"
	"time"
)

const defaultSessionCacheTTL = 2 * time.Minute

// SessionVerifier cocok secara struktural dengan middleware.SessionChecker dan service.AuthService
// sehingga paket cache tetap bebas siklus import.
type SessionVerifier interface {
	CheckSession(ctx context.Context, sessionID string) error
}

// SessionCache membungkus pengecekan sesi aktif dengan Redis Cache-Aside + versioned namespace
// per user. Saat sesi dicabut (logout, ganti password, pindah HP, hapus akun), pemanggil cukup
// menaikkan versi user (O(1) INCR) sehingga token yang dicabut langsung ditolak seketika.
type SessionCache struct {
	base  SessionVerifier
	store Store
	ttl   time.Duration
}

func NewSessionCache(base SessionVerifier, store Store, ttl time.Duration) *SessionCache {
	if store == nil {
		store = NoopStore{}
	}
	if ttl <= 0 {
		ttl = defaultSessionCacheTTL
	}
	return &SessionCache{base: base, store: store, ttl: ttl}
}

// CheckSession menjaga kompatibilitas dengan interface middleware.SessionChecker lama.
func (c *SessionCache) CheckSession(ctx context.Context, sessionID string) error {
	return c.base.CheckSession(ctx, sessionID)
}

// CheckUserSession dipakai middleware.RequireActiveSession: cek Redis dulu; hanya sesi aktif
// yang di-cache. Error pencabutan (revoked/moved/reused) tidak pernah di-cache sebagai valid.
func (c *SessionCache) CheckUserSession(ctx context.Context, userID, sessionID string) error {
	if userID == "" || sessionID == "" {
		return c.base.CheckSession(ctx, sessionID)
	}
	key := c.sessionKey(ctx, userID, sessionID)
	if _, ok := c.store.Get(ctx, key); ok {
		return nil
	}
	if err := c.base.CheckSession(ctx, sessionID); err != nil {
		return err
	}
	c.store.Set(ctx, key, []byte("1"), c.ttl)
	return nil
}

// InvalidateUser membatalkan seluruh cache sesi aktif milik userID secara atomik dalam O(1).
func (c *SessionCache) InvalidateUser(ctx context.Context, userID string) {
	if userID == "" {
		return
	}
	c.store.BumpVersion(ctx, sessionVersionKey(userID))
}

func (c *SessionCache) sessionKey(ctx context.Context, userID, sessionID string) string {
	ver := c.store.Version(ctx, sessionVersionKey(userID))
	return "sess:ok:" + userID + ":v" + ver + ":" + sessionID
}

func sessionVersionKey(userID string) string {
	return "v:sess:" + userID
}
