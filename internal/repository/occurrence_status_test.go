package repository_test

import (
	"app-kita/internal/testdb"
	"testing"
	"time"
)

// occurrence_status() adalah satu-satunya tempat logika status di server (§6.1, P5). Test ini
// memanggilnya langsung untuk setiap cabang. Kalau fungsinya diubah sampai salah satu cabang
// bergeser -- terutama MISSED tanpa bukti notifikasi -- test ini merah (Lampiran A #2).
func TestOccurrenceStatus_EveryBranch(t *testing.T) {
	db := testdb.Open(t)
	now := time.Now().UTC()
	past := now.Add(-3 * time.Hour)  // jendela 120 menit sudah lewat
	inside := now.Add(-time.Hour)    // masih di dalam jendela
	future := now.Add(2 * time.Hour) // belum jatuh tempo

	cases := []struct {
		name, outcome, delivery string
		due                     time.Time
		want                    string
	}{
		{"taken menang atas apa pun", "TAKEN", "UNKNOWN", past, "TAKEN"},
		{"skipped menang atas apa pun", "SKIPPED", "SHOWN", past, "SKIPPED"},
		{"belum jatuh tempo", "NONE", "UNKNOWN", future, "PENDING"},
		{"masih dalam jendela", "NONE", "SHOWN", inside, "PENDING"},
		{"lewat jendela, alarm tampil", "NONE", "SHOWN", past, "MISSED"},
		{"lewat jendela, alarm tidak diketahui", "NONE", "UNKNOWN", past, "UNREMINDED"},
		{"lewat jendela, alarm ditekan OS", "NONE", "SUPPRESSED", past, "UNREMINDED"},
		{"snoozed lalu dibiarkan, alarm tampil", "SNOOZED", "SHOWN", past, "MISSED"},
		{"snoozed masih dalam jendela", "SNOOZED", "SHOWN", inside, "PENDING"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			if err := db.Raw(`SELECT occurrence_status(?, ?, ?, 120)`, tc.outcome, tc.delivery, tc.due).
				Scan(&got).Error; err != nil {
				t.Fatalf("query: %v", err)
			}
			if got != tc.want {
				t.Fatalf("occurrence_status(%s, %s) = %s, mau %s", tc.outcome, tc.delivery, got, tc.want)
			}
		})
	}
}
