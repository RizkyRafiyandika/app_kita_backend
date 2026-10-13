package ratelimit

import (
	"context"
	"testing"
	"time"
)

// clock palsu supaya refill berbasis waktu bisa diuji tanpa benar-benar menunggu.
type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time   { return f.t }
func (f *fakeClock) advance(d time.Duration) { f.t = f.t.Add(d) }

func newTestMemory(c *fakeClock) *memoryLimiter {
	m := NewMemory()
	m.now = c.now
	return m
}

func TestRuleFromWindow(t *testing.T) {
	r := RuleFromWindow(30, time.Minute)
	if r.Capacity != 30 {
		t.Errorf("Capacity = %v, mau 30", r.Capacity)
	}
	if r.RefillPerSecond != 0.5 {
		t.Errorf("RefillPerSecond = %v, mau 0.5", r.RefillPerSecond)
	}
}

func TestMemory_BurstThenDeny(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	m := newTestMemory(clk)
	rule := RuleFromWindow(3, time.Minute) // kapasitas 3, refill 0.05/dtk

	// Ember mulai penuh: 3 request pertama lolos.
	for i := 0; i < 3; i++ {
		d, err := m.Allow(ctx, "k", rule)
		if err != nil {
			t.Fatal(err)
		}
		if !d.Allowed {
			t.Fatalf("request ke-%d harusnya lolos", i+1)
		}
	}

	// Request ke-4 ditolak, dan memberi RetryAfter > 0.
	d, _ := m.Allow(ctx, "k", rule)
	if d.Allowed {
		t.Fatal("request ke-4 harusnya ditolak")
	}
	if d.RetryAfter <= 0 {
		t.Fatalf("RetryAfter = %v, mau > 0", d.RetryAfter)
	}
}

func TestRulePerSecond_OnePerSecondNoBurst(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	m := newTestMemory(clk)
	rule := RulePerSecond(1, 1) // 1 req/detik, burst 1

	// Hit pertama lolos.
	if d, _ := m.Allow(ctx, "k", rule); !d.Allowed {
		t.Fatal("hit 1 harusnya lolos")
	}
	// Hit ke-2 pada waktu yang sama ditolak: ember kosong, tanpa burst.
	if d, _ := m.Allow(ctx, "k", rule); d.Allowed {
		t.Fatal("hit 2 dalam detik yang sama harusnya 429")
	}
	// Maju < 1 detik: masih ditolak (belum terkumpul 1 token penuh).
	clk.advance(500 * time.Millisecond)
	if d, _ := m.Allow(ctx, "k", rule); d.Allowed {
		t.Fatal("0.5 detik kemudian harusnya masih 429")
	}
	// Total genap 1 detik dari hit pertama: token terisi 1 -> lolos.
	clk.advance(500 * time.Millisecond)
	if d, _ := m.Allow(ctx, "k", rule); !d.Allowed {
		t.Fatal("setelah 1 detik harusnya lolos lagi")
	}
}

func TestMemory_RefillOverTime(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	m := newTestMemory(clk)
	rule := RuleFromWindow(2, time.Second) // refill 2 token/detik

	// Habiskan 2 token.
	m.Allow(ctx, "k", rule)
	m.Allow(ctx, "k", rule)
	if d, _ := m.Allow(ctx, "k", rule); d.Allowed {
		t.Fatal("harusnya ditolak setelah 2 token habis")
	}

	// Maju 0.5 detik -> +1 token (2/detik * 0.5).
	clk.advance(500 * time.Millisecond)
	if d, _ := m.Allow(ctx, "k", rule); !d.Allowed {
		t.Fatal("harusnya lolos setelah refill 1 token")
	}
	// Token itu langsung dipakai, jadi berikutnya ditolak lagi.
	if d, _ := m.Allow(ctx, "k", rule); d.Allowed {
		t.Fatal("harusnya ditolak lagi")
	}
}

func TestMemory_RefillCappedAtCapacity(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	m := newTestMemory(clk)
	rule := RuleFromWindow(2, time.Second)

	m.Allow(ctx, "k", rule) // sisa 1

	// Maju lama: token tidak boleh melebihi kapasitas (2), bukan menumpuk tak terbatas.
	clk.advance(time.Hour)
	// Harus bisa 2x lolos lalu ditolak (bukan lebih).
	if d, _ := m.Allow(ctx, "k", rule); !d.Allowed {
		t.Fatal("lolos 1")
	}
	if d, _ := m.Allow(ctx, "k", rule); !d.Allowed {
		t.Fatal("lolos 2")
	}
	if d, _ := m.Allow(ctx, "k", rule); d.Allowed {
		t.Fatal("ke-3 harusnya ditolak: token di-cap pada kapasitas")
	}
}

func TestMemory_Refund(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	m := newTestMemory(clk)
	rule := RuleFromWindow(1, time.Minute) // kapasitas 1

	// Ambil satu-satunya token -> ember kosong.
	if d, _ := m.Allow(ctx, "k", rule); !d.Allowed {
		t.Fatal("request pertama harusnya lolos")
	}
	if d, _ := m.Allow(ctx, "k", rule); d.Allowed {
		t.Fatal("ember harusnya kosong")
	}

	// Refund mengembalikan token -> request berikutnya lolos lagi.
	m.Refund(ctx, "k", rule)
	if d, _ := m.Allow(ctx, "k", rule); !d.Allowed {
		t.Fatal("setelah refund harusnya lolos")
	}
}

func TestMemory_KeysIndependent(t *testing.T) {
	ctx := context.Background()
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	m := newTestMemory(clk)
	rule := RuleFromWindow(1, time.Minute)

	m.Allow(ctx, "a", rule) // habiskan ember a
	// Ember b tidak terpengaruh.
	if d, _ := m.Allow(ctx, "b", rule); !d.Allowed {
		t.Fatal("ember b harusnya independen dari a")
	}
}

func TestMemory_GCPrunesIdle(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	m := newTestMemory(clk)
	rule := RuleFromWindow(1, time.Minute)
	m.Allow(context.Background(), "k", rule)

	if len(m.buckets) != 1 {
		t.Fatalf("mau 1 ember, ada %d", len(m.buckets))
	}
	clk.advance(time.Hour)
	m.gc(30 * time.Minute)
	if len(m.buckets) != 0 {
		t.Fatalf("ember menganggur harusnya dipangkas, sisa %d", len(m.buckets))
	}
}
