package config

import (
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"
)

// MonitoringPolicy menyimpan seluruh ambang batas kebijakan pemantauan & pindah HP di satu tempat.
// Nilai default aman didefinisikan di kode dan seluruhnya bisa di-override lewat ENV variable
// (`POLICY_*`), sehingga siap langsung dimigrasikan ke Infisical / SOPS / secret manager tanpa
// mengubah kode.
type MonitoringPolicy struct {
	// ContactLostAfter: durasi HP Patient diam sebelum ditandai CONTACT_LOST (default 12 jam).
	ContactLostAfter time.Duration
	// LongOfflineSuppressAfter: durasi HP Patient diam sebelum server menahan spam pengingat rutin
	// (dose_due, NO_REPORT, & pengingat kontrol) dan cukup mengirim ringkasan CONTACT_LOST harian
	// (default 24 jam).
	LongOfflineSuppressAfter time.Duration
	// SuggestPauseAfter: durasi HP Patient diam sebelum FCM CONTACT_LOST menyertakan aksi
	// "Jeda sampai aktif" (default 24 jam / hari ke-2).
	SuggestPauseAfter time.Duration
	// OfflineMuteActionMinRemind: pengingat dose_due offline ke-N yang mulai menyertakan tombol
	// cepat "Jeda sampai aktif" di FCM (default ke-2).
	OfflineMuteActionMinRemind int
	// TransferAutoApproveAfter: batas waktu persetujuan otomatis pindah HP tanpa jawaban HP lama
	// (default 24 jam).
	TransferAutoApproveAfter time.Duration
}

func DefaultMonitoringPolicy() MonitoringPolicy {
	return MonitoringPolicy{
		ContactLostAfter:           12 * time.Hour,
		LongOfflineSuppressAfter:   24 * time.Hour,
		SuggestPauseAfter:          24 * time.Hour,
		OfflineMuteActionMinRemind: 2,
		TransferAutoApproveAfter:   24 * time.Hour,
	}
}

// Normalize menjamin invariant kebijakan agar konfigurasi ENV yang keliru tidak merusak sistem.
func (p MonitoringPolicy) Normalize() MonitoringPolicy {
	def := DefaultMonitoringPolicy()
	if p.ContactLostAfter <= 0 {
		p.ContactLostAfter = def.ContactLostAfter
	}
	if p.LongOfflineSuppressAfter < p.ContactLostAfter {
		p.LongOfflineSuppressAfter = max(def.LongOfflineSuppressAfter, p.ContactLostAfter)
	}
	if p.SuggestPauseAfter < p.ContactLostAfter {
		p.SuggestPauseAfter = max(def.SuggestPauseAfter, p.ContactLostAfter)
	}
	if p.OfflineMuteActionMinRemind < 1 {
		p.OfflineMuteActionMinRemind = def.OfflineMuteActionMinRemind
	}
	if p.TransferAutoApproveAfter < time.Minute {
		p.TransferAutoApproveAfter = def.TransferAutoApproveAfter
	}
	return p
}

// LoadMonitoringPolicy membaca policy dari ENV (`POLICY_*`) dengan fallback aman ke default.
func LoadMonitoringPolicy() MonitoringPolicy {
	def := DefaultMonitoringPolicy()
	p := MonitoringPolicy{
		ContactLostAfter:           parseDurationEnv("POLICY_CONTACT_LOST_AFTER", def.ContactLostAfter),
		LongOfflineSuppressAfter:   parseDurationEnv("POLICY_LONG_OFFLINE_SUPPRESS_AFTER", def.LongOfflineSuppressAfter),
		SuggestPauseAfter:          parseDurationEnv("POLICY_SUGGEST_PAUSE_AFTER", def.SuggestPauseAfter),
		OfflineMuteActionMinRemind: parseIntEnv("POLICY_OFFLINE_MUTE_ACTION_MIN_REMIND", def.OfflineMuteActionMinRemind),
		TransferAutoApproveAfter:   parseDurationEnv("POLICY_TRANSFER_AUTO_APPROVE_AFTER", def.TransferAutoApproveAfter),
	}
	return p.Normalize()
}

var (
	policyMu     sync.RWMutex
	activePolicy = DefaultMonitoringPolicy()
)

// ActiveMonitoringPolicy mengembalikan kebijakan aktif saat runtime (default untuk test, atau
// hasil LoadMonitoringPolicy() yang dipasang di cmd/api/main.go).
func ActiveMonitoringPolicy() MonitoringPolicy {
	policyMu.RLock()
	defer policyMu.RUnlock()
	return activePolicy
}

// SetActiveMonitoringPolicy menetapkan kebijakan aktif untuk proses ini.
func SetActiveMonitoringPolicy(p MonitoringPolicy) {
	policyMu.Lock()
	activePolicy = p.Normalize()
	policyMu.Unlock()
}

func parseDurationEnv(key string, fallback time.Duration) time.Duration {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		slog.Warn("policy: nilai durasi ENV tidak valid, memakai default", "key", key, "value", raw, "default", fallback.String())
		return fallback
	}
	return d
}

func parseIntEnv(key string, fallback int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		slog.Warn("policy: nilai angka ENV tidak valid, memakai default", "key", key, "value", raw, "default", fallback)
		return fallback
	}
	return n
}
