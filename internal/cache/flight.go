package cache

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"golang.org/x/sync/singleflight"
)

const defaultFlightTimeout = 15 * time.Second

// Flight menggabungkan Cache-Aside berbasis Store dengan singleflight per key.
// Request paralel untuk key yang sama saat cache kosong/kedaluwarsa cukup menjalankan 1 loader
// memakai context terisolasi (context.WithoutCancel) agar pembatalan satu pemanggil tidak
// menggagalkan pemanggil lain yang ikut menunggu hasil yang sama.
type Flight struct {
	store   Store
	group   singleflight.Group
	timeout time.Duration
}

// NewFlight membuat Flight reusable untuk service yang membutuhkan cache JSON anti-stampede.
// Jika store == nil, otomatis memakai NoopStore; jika timeout <= 0, memakai default 15 detik.
func NewFlight(store Store, timeout time.Duration) *Flight {
	if store == nil {
		store = NoopStore{}
	}
	if timeout <= 0 {
		timeout = defaultFlightTimeout
	}
	return &Flight{store: store, timeout: timeout}
}

// FetchJSON membaca payload JSON dari cache, atau memuat via loader dengan singleflight
// per key ketika cache kosong/rusak. Hasil loader dibagikan in-memory ke semua pemanggil paralel
// dan disimpan ke cache Store dengan TTL yang ditentukan.
func FetchJSON[T any](
	ctx context.Context,
	f *Flight,
	key string,
	ttl time.Duration,
	label string,
	loader func(context.Context) (T, error),
) (T, error) {
	if f == nil || key == "" {
		return loader(ctx)
	}
	if raw, ok := f.store.Get(ctx, key); ok {
		var out T
		if err := json.Unmarshal(raw, &out); err == nil {
			return out, nil
		}
		slog.Warn("cache: unmarshal "+label+" gagal, fallback ke loader", "key", key)
	}

	v, err, _ := f.group.Do(key, func() (any, error) {
		if raw, ok := f.store.Get(ctx, key); ok {
			var out T
			if uerr := json.Unmarshal(raw, &out); uerr == nil {
				return out, nil
			}
		}
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.timeout)
		defer cancel()

		res, lerr := loader(sfCtx)
		if lerr != nil {
			return nil, lerr
		}
		if raw, merr := json.Marshal(res); merr == nil {
			f.store.Set(sfCtx, key, raw, ttl)
		}
		return res, nil
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return v.(T), nil
}
