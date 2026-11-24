package scheduler

import (
	"testing"

	"app-kita/internal/model"
	"app-kita/internal/notifier"
)

func TestDoseAlertsOpenObservedPatient(t *testing.T) {
	c := &model.SweepCandidate{ID: "occ-1", PatientID: "pat-1"}
	for _, typ := range []string{model.StatusMissed, model.StatusUnreminded, model.NotifNoReport, model.NotifLateReport} {
		if got := alertData(c, typ)[notifier.DataKeyRoute]; got != notifier.RouteObserved("pat-1") {
			t.Fatalf("%s: ketuk notifikasi harus membuka status harian Patient, dapat %q", typ, got)
		}
	}
}
