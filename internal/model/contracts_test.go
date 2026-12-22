package model_test

import (
	"app-kita/internal/model"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// TestContracts_* membuktikan struct Go benar-benar menghasilkan (dan menerima) bentuk JSON
// yang didokumentasikan di contracts/golden/ (§13.2 poin 4). Kalau field berubah nama/tipe tanpa
// sengaja, test ini merah duluan -- sebelum sisi Android diam-diam berselisih bentuk data.
func TestContracts_SharedItem(t *testing.T) {
	golden := readGolden(t, "shared_item.json")

	var item model.SharedItem
	if err := json.Unmarshal(golden, &item); err != nil {
		t.Fatalf("golden gagal di-unmarshal ke model.SharedItem: %v", err)
	}

	roundTrip, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal ulang: %v", err)
	}

	assertJSONEqual(t, golden, roundTrip)
}

func TestContracts_Occurrence(t *testing.T) {
	assertRoundTrip[model.Occurrence](t, "occurrence.json")
}

func TestContracts_ControlVisit(t *testing.T) {
	assertRoundTrip[model.ControlVisit](t, "control_visit.json")
}

func TestContracts_SyncRequestAndResponse(t *testing.T) {
	assertRoundTrip[model.SyncRequest](t, "sync_request.json")
	assertRoundTrip[model.SyncResponse](t, "sync_response.json")
}

func TestContracts_CreateProposalRequest(t *testing.T) {
	assertRoundTrip[model.CreateProposalRequest](t, "create_proposal_request.json")
}

func assertRoundTrip[T any](t *testing.T, name string) {
	t.Helper()
	golden := readGolden(t, name)
	var v T
	if err := json.Unmarshal(golden, &v); err != nil {
		t.Fatalf("golden %s gagal di-unmarshal ke %T: %v", name, v, err)
	}
	roundTrip, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal ulang %s: %v", name, err)
	}
	assertJSONEqual(t, golden, roundTrip)
}

func readGolden(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../contracts/golden/" + name)
	if err != nil {
		t.Fatalf("baca golden %s: %v", name, err)
	}
	return b
}

func assertJSONEqual(t *testing.T, golden, got []byte) {
	t.Helper()
	var want, have map[string]any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatalf("unmarshal golden ke map: %v", err)
	}
	if err := json.Unmarshal(got, &have); err != nil {
		t.Fatalf("unmarshal hasil ke map: %v", err)
	}
	if !reflect.DeepEqual(want, have) {
		t.Fatalf("bentuk JSON berubah dari contracts/golden\ngolden: %s\ndapat:  %s", golden, got)
	}
}
