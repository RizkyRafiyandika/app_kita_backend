package service

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestContracts_ObservedResponses(t *testing.T) {
	assertServiceGolden[ObservedToday](t, "observed_today.json")
	assertServiceGolden[ObservedHistory](t, "observed_history.json")
}

func TestContracts_ProposedValues(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/golden/proposed_values.json")
	if err != nil {
		t.Fatalf("baca proposed_values.json: %v", err)
	}
	var cases map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("unmarshal proposed_values.json: %v", err)
	}
	if len(cases) != 3 {
		t.Fatalf("mau 3 bentuk field proposal, dapat %d", len(cases))
	}
	for field, val := range cases {
		got, err := canonicalProposedValue(field, val)
		if err != nil {
			t.Fatalf("canonicalProposedValue(%s) gagal: %v", field, err)
		}
		var wantMap, gotMap map[string]any
		_ = json.Unmarshal(val, &wantMap)
		_ = json.Unmarshal(got, &gotMap)
		if !reflect.DeepEqual(wantMap, gotMap) {
			t.Fatalf("field %s berubah: golden=%s dapat=%s", field, val, got)
		}
	}
}

func assertServiceGolden[T any](t *testing.T, name string) {
	t.Helper()
	golden, err := os.ReadFile("../../contracts/golden/" + name)
	if err != nil {
		t.Fatalf("baca golden %s: %v", name, err)
	}
	var v T
	if err := json.Unmarshal(golden, &v); err != nil {
		t.Fatalf("golden %s gagal di-unmarshal ke %T: %v", name, v, err)
	}
	roundTrip, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal ulang %s: %v", name, err)
	}
	var want, have map[string]any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatalf("unmarshal golden %s: %v", name, err)
	}
	if err := json.Unmarshal(roundTrip, &have); err != nil {
		t.Fatalf("unmarshal hasil %s: %v", name, err)
	}
	if !reflect.DeepEqual(want, have) {
		t.Fatalf("bentuk JSON %s berubah dari contracts/golden\ngolden: %s\ndapat:  %s", name, golden, roundTrip)
	}
}
