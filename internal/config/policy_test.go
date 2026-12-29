package config

import (
	"testing"
	"time"
)

func TestLoadMonitoringPolicy_DefaultsAndOverrides(t *testing.T) {
	def := LoadMonitoringPolicy()
	if def.ContactLostAfter != 12*time.Hour {
		t.Fatalf("ContactLostAfter default=%v, mau 12h", def.ContactLostAfter)
	}
	if def.LongOfflineSuppressAfter != 24*time.Hour {
		t.Fatalf("LongOfflineSuppressAfter default=%v, mau 24h", def.LongOfflineSuppressAfter)
	}
	if def.SuggestPauseAfter != 24*time.Hour {
		t.Fatalf("SuggestPauseAfter default=%v, mau 24h", def.SuggestPauseAfter)
	}
	if def.OfflineMuteActionMinRemind != 2 {
		t.Fatalf("OfflineMuteActionMinRemind default=%d, mau 2", def.OfflineMuteActionMinRemind)
	}
	if def.TransferAutoApproveAfter != 24*time.Hour {
		t.Fatalf("TransferAutoApproveAfter default=%v, mau 24h", def.TransferAutoApproveAfter)
	}

	t.Setenv("POLICY_CONTACT_LOST_AFTER", "6h")
	t.Setenv("POLICY_LONG_OFFLINE_SUPPRESS_AFTER", "36h")
	t.Setenv("POLICY_SUGGEST_PAUSE_AFTER", "48h")
	t.Setenv("POLICY_OFFLINE_MUTE_ACTION_MIN_REMIND", "3")
	t.Setenv("POLICY_TRANSFER_AUTO_APPROVE_AFTER", "12h")

	custom := LoadMonitoringPolicy()
	if custom.ContactLostAfter != 6*time.Hour ||
		custom.LongOfflineSuppressAfter != 36*time.Hour ||
		custom.SuggestPauseAfter != 48*time.Hour ||
		custom.OfflineMuteActionMinRemind != 3 ||
		custom.TransferAutoApproveAfter != 12*time.Hour {
		t.Fatalf("override ENV tidak terbaca dengan benar: %+v", custom)
	}
}

func TestMonitoringPolicy_NormalizeGuardsInvariants(t *testing.T) {
	t.Setenv("POLICY_CONTACT_LOST_AFTER", "18h")
	t.Setenv("POLICY_LONG_OFFLINE_SUPPRESS_AFTER", "4h") // lebih kecil dari ContactLostAfter
	t.Setenv("POLICY_SUGGEST_PAUSE_AFTER", "invalid")
	t.Setenv("POLICY_OFFLINE_MUTE_ACTION_MIN_REMIND", "-1")

	p := LoadMonitoringPolicy()
	if p.ContactLostAfter != 18*time.Hour {
		t.Fatalf("ContactLostAfter=%v, mau 18h", p.ContactLostAfter)
	}
	if p.LongOfflineSuppressAfter < p.ContactLostAfter {
		t.Fatalf("LongOfflineSuppressAfter (%v) tidak boleh < ContactLostAfter (%v)", p.LongOfflineSuppressAfter, p.ContactLostAfter)
	}
	if p.SuggestPauseAfter < p.ContactLostAfter {
		t.Fatalf("SuggestPauseAfter (%v) tidak boleh < ContactLostAfter (%v)", p.SuggestPauseAfter, p.ContactLostAfter)
	}
	if p.OfflineMuteActionMinRemind != 2 {
		t.Fatalf("OfflineMuteActionMinRemind invalid harus fallback ke 2, dapat %d", p.OfflineMuteActionMinRemind)
	}
}
