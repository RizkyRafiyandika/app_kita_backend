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
	golden := readGolden(t, "occurrence.json")

	var occ model.Occurrence
	if err := json.Unmarshal(golden, &occ); err != nil {
		t.Fatalf("golden gagal di-unmarshal ke model.Occurrence: %v", err)
	}

	roundTrip, err := json.Marshal(occ)
	if err != nil {
		t.Fatalf("marshal ulang: %v", err)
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
