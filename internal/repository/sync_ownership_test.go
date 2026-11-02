package repository_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/testdb"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func syncOcc(id, itemID string, dueAt time.Time, outcome string, rev int64) model.Occurrence {
	return model.Occurrence{
		ID: id, ItemID: itemID, DueAt: dueAt, WindowMin: 120, LocalLabel: "07:00",
		LocalDate: model.DateOnly(dueAt), DeliveryState: model.DeliveryShown,
		Outcome: outcome, NotifyObserver: true, ClientRev: rev,
	}
}

func syncAs(t *testing.T, tx *gorm.DB, patientID, deviceID string, items []model.SharedItem, occs []model.Occurrence) repository.SyncResult {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	res, err := repository.NewSyncRepository(tx).Sync(context.Background(), repository.SyncInput{
		PatientID: patientID, DeviceID: deviceID, Now: now, HorizonUntil: now.Add(24 * time.Hour),
		Items: items, Occurrences: occs,
	})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return res
}

// H2: Observer tahu occurrence_id milik Patient dari GET /observed. Mengirim id itu lewat sync
// akunnya sendiri tidak boleh mengubah baris milik Patient.
func TestSync_CannotOverwriteOtherPatientsRows(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	victim := testdb.User(t, tx)
	victimDev := testdb.Device(t, tx, victim, time.Now())
	attacker := testdb.User(t, tx)
	attackerDev := testdb.Device(t, tx, attacker, time.Now())

	label := "Obat Ibu"
	itemID, occID := uuid.NewString(), uuid.NewString()
	due := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	syncAs(t, tx, victim, victimDev,
		[]model.SharedItem{{ID: itemID, PublicLabel: &label, IsActive: true}},
		[]model.Occurrence{syncOcc(occID, itemID, due, model.OutcomeNone, 1)})

	evil := "diganti"
	res := syncAs(t, tx, attacker, attackerDev,
		[]model.SharedItem{{ID: itemID, PublicLabel: &evil, IsActive: false}},
		[]model.Occurrence{syncOcc(occID, itemID, due, model.OutcomeTaken, 999)})

	if !slices.Contains(res.Rejected, occID) || !slices.Contains(res.Rejected, itemID) {
		t.Fatalf("baris milik patient lain harus masuk rejected, dapat %v", res.Rejected)
	}
	var occ model.Occurrence
	tx.First(&occ, "id = ?", occID)
	if occ.PatientID != victim || occ.Outcome != model.OutcomeNone || occ.ClientRev != 1 {
		t.Fatalf("occurrence korban berubah: patient=%s outcome=%s rev=%d", occ.PatientID, occ.Outcome, occ.ClientRev)
	}
	var item model.SharedItem
	tx.First(&item, "id = ?", itemID)
	if item.PatientID != victim || item.PublicLabel == nil || *item.PublicLabel != label || !item.IsActive {
		t.Fatalf("item korban berubah: %+v", item)
	}
}

// M12: slot yang sama (patient, item, due_at) dengan id baru -- mis. setelah reinstall -- harus
// meng-update baris yang ada, bukan menggagalkan seluruh batch.
func TestSync_SameSlotNewID_UpdatesExistingRow(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	patient := testdb.User(t, tx)
	dev := testdb.Device(t, tx, patient, time.Now())

	itemID := uuid.NewString()
	due := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	first, second := uuid.NewString(), uuid.NewString()

	syncAs(t, tx, patient, dev, nil, []model.Occurrence{syncOcc(first, itemID, due, model.OutcomeNone, 1)})
	res := syncAs(t, tx, patient, dev, nil, []model.Occurrence{syncOcc(second, itemID, due, model.OutcomeTaken, 2)})

	if res.Accepted != 1 || len(res.Rejected) != 0 {
		t.Fatalf("mau accepted=1 rejected=[], dapat %d %v", res.Accepted, res.Rejected)
	}
	var rows []model.Occurrence
	tx.Where("patient_id = ? AND item_id = ?", patient, itemID).Find(&rows)
	if len(rows) != 1 || rows[0].Outcome != model.OutcomeTaken {
		t.Fatalf("mau satu baris TAKEN, dapat %+v", rows)
	}
}

// Id yang sama untuk slot berbeda adalah bug klien. Ditolak per baris, batch lain tetap jalan.
func TestSync_SameIDDifferentSlot_Rejected(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	patient := testdb.User(t, tx)
	dev := testdb.Device(t, tx, patient, time.Now())

	itemID, occID, otherID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	due := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)

	syncAs(t, tx, patient, dev, nil, []model.Occurrence{syncOcc(occID, itemID, due, model.OutcomeNone, 1)})
	res := syncAs(t, tx, patient, dev, nil, []model.Occurrence{
		syncOcc(occID, itemID, due.Add(time.Hour), model.OutcomeNone, 2),
		syncOcc(otherID, itemID, due.Add(2*time.Hour), model.OutcomeNone, 1),
	})

	if !slices.Equal(res.Rejected, []string{occID}) || res.Accepted != 1 {
		t.Fatalf("mau rejected=[%s] accepted=1, dapat %v %d", occID, res.Rejected, res.Accepted)
	}
}

// M5: HP yang sudah "dipindahkan" (tidak aktif) tidak boleh lagi menulis riwayat (§12.4).
func TestSync_InactiveDevice_Rejected(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	patient := testdb.User(t, tx)
	dev := testdb.Device(t, tx, patient, time.Now())
	tx.Exec(`UPDATE devices SET is_active = false WHERE id = ?`, dev)

	now := time.Now().UTC()
	_, err := repository.NewSyncRepository(tx).Sync(context.Background(), repository.SyncInput{
		PatientID: patient, DeviceID: dev, Now: now, HorizonUntil: now.Add(time.Hour),
	})
	if !errors.Is(err, repository.ErrDeviceInactive) {
		t.Fatalf("mau ErrDeviceInactive, dapat %v", err)
	}

	// Device milik akun lain juga ditolak, walau aktif.
	other := testdb.User(t, tx)
	otherDev := testdb.Device(t, tx, other, time.Now())
	_, err = repository.NewSyncRepository(tx).Sync(context.Background(), repository.SyncInput{
		PatientID: patient, DeviceID: otherDev, Now: now, HorizonUntil: now.Add(time.Hour),
	})
	if !errors.Is(err, repository.ErrDeviceInactive) {
		t.Fatalf("device milik akun lain: mau ErrDeviceInactive, dapat %v", err)
	}
}

// Pasang ulang tanpa cadangan: HP mengirim daftar obat aktif yang baru. Obat lama yang tidak ada
// di daftar dinonaktifkan, rencana dosis ke depannya dihapus, riwayat yang sudah terjadi tetap.
func TestSync_ActiveItemIDs_PrunesOrphans(t *testing.T) {
	tx := testdb.Tx(t, testdb.Open(t))
	patient := testdb.User(t, tx)
	dev := testdb.Device(t, tx, patient, time.Now())
	other := testdb.User(t, tx)
	otherDev := testdb.Device(t, tx, other, time.Now())

	now := time.Now().UTC().Truncate(time.Second)
	oldItem, keptItem, otherItem := uuid.NewString(), uuid.NewString(), uuid.NewString()
	plan := func(item string, due time.Time) model.Occurrence {
		o := syncOcc(uuid.NewString(), item, due, model.OutcomeNone, 1)
		o.DeliveryState = model.DeliveryUnknown
		return o
	}
	pastOld := syncOcc(uuid.NewString(), oldItem, now.Add(-3*time.Hour), model.OutcomeTaken, 1)
	futureOld := plan(oldItem, now.Add(3*time.Hour))
	futureKept := plan(keptItem, now.Add(3*time.Hour))
	futureOther := plan(otherItem, now.Add(3*time.Hour))

	syncAs(t, tx, patient, dev,
		[]model.SharedItem{{ID: oldItem, IsActive: true}, {ID: keptItem, IsActive: true}},
		[]model.Occurrence{pastOld, futureOld, futureKept})
	syncAs(t, tx, other, otherDev, []model.SharedItem{{ID: otherItem, IsActive: true}}, []model.Occurrence{futureOther})

	newItem := uuid.NewString()
	keep := []string{keptItem, newItem}
	_, err := repository.NewSyncRepository(tx).Sync(context.Background(), repository.SyncInput{
		PatientID: patient, DeviceID: dev, Now: now, HorizonUntil: now.Add(24 * time.Hour),
		Items:         []model.SharedItem{{ID: newItem, IsActive: true}},
		ActiveItemIDs: &keep,
	})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}

	active := func(id string) bool {
		var it model.SharedItem
		tx.First(&it, "id = ?", id)
		return it.IsActive
	}
	exists := func(id string) bool {
		var n int64
		tx.Model(&model.Occurrence{}).Where("id = ?", id).Count(&n)
		return n == 1
	}
	if active(oldItem) || !active(keptItem) || !active(newItem) || !active(otherItem) {
		t.Fatalf("status aktif salah: old=%v kept=%v new=%v other=%v",
			active(oldItem), active(keptItem), active(newItem), active(otherItem))
	}
	if exists(futureOld.ID) {
		t.Fatal("rencana dosis obat lama harus dihapus")
	}
	if !exists(pastOld.ID) || !exists(futureKept.ID) || !exists(futureOther.ID) {
		t.Fatal("riwayat, rencana obat yang masih ada, dan data patient lain tidak boleh tersentuh")
	}

	// Daftar kosong: HP tidak punya obat aktif sama sekali.
	empty := []string{}
	if _, err := repository.NewSyncRepository(tx).Sync(context.Background(), repository.SyncInput{
		PatientID: patient, DeviceID: dev, Now: now, HorizonUntil: now.Add(24 * time.Hour), ActiveItemIDs: &empty,
	}); err != nil {
		t.Fatalf("Sync kosong: %v", err)
	}
	if active(keptItem) || active(newItem) || exists(futureKept.ID) || !active(otherItem) {
		t.Fatal("daftar kosong harus menonaktifkan semua obat patient ini saja")
	}

	// Akun kembali ke HP yang masih menyimpan obatnya: obat di daftar aktif hidup lagi.
	back := []string{keptItem}
	if _, err := repository.NewSyncRepository(tx).Sync(context.Background(), repository.SyncInput{
		PatientID: patient, DeviceID: dev, Now: now, HorizonUntil: now.Add(24 * time.Hour), ActiveItemIDs: &back,
	}); err != nil {
		t.Fatalf("Sync kembali: %v", err)
	}
	if !active(keptItem) || active(newItem) || active(oldItem) {
		t.Fatal("obat di daftar aktif harus aktif lagi, yang lain tetap nonaktif")
	}

	// nil (app versi lama): tidak ada yang dibersihkan.
	revived := syncAs(t, tx, patient, dev, []model.SharedItem{{ID: keptItem, IsActive: true}}, nil)
	if revived.Accepted != 1 || !active(keptItem) {
		t.Fatal("tanpa active_item_ids, sync biasa tidak boleh membersihkan apa pun")
	}
}
