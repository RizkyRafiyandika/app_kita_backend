package cache

import (
	"context"
	"sync"
)

// Namespace helper untuk invalidasi O(1) cache keluarga (overview & history).
func FamilyUserVersionKey(userID string) string       { return "v:fam:" + userID }
func FamilyPatientVersionKey(patientID string) string { return "v:pat:" + patientID }

// Hook ringan lintas service (pola yang sama dengan notifier.WakeOutbox) agar service domain
// tetap bersih tanpa mengubah konstruktor maupun memecah test unit yang sudah ada.
var (
	hookMu             sync.RWMutex
	sessionInvalidator func(ctx context.Context, userID string)
	familyStore        Store
)

// RegisterHooks memasang store & session cache aktif saat server boot. Panggil dengan nil di test
// untuk kembali ke no-op.
func RegisterHooks(store Store, sess *SessionCache) {
	hookMu.Lock()
	defer hookMu.Unlock()
	familyStore = store
	if sess != nil {
		sessionInvalidator = sess.InvalidateUser
	} else {
		sessionInvalidator = nil
	}
}

// InvalidateSessionUser dipanggil setelah transaksi DB mencabut sesi user (logout, ganti password,
// pindah HP, hapus akun, atau refresh token reuse).
func InvalidateSessionUser(ctx context.Context, userID string) {
	if userID == "" {
		return
	}
	hookMu.RLock()
	fn := sessionInvalidator
	hookMu.RUnlock()
	if fn != nil {
		fn(ctx, userID)
	}
}

// InvalidateFamilyPatient dipanggil sesudah sync atau perubahan relasi pada patientID:
// menaikkan versi history patient serta versi overview seluruh observer yang terdampak.
func InvalidateFamilyPatient(ctx context.Context, patientID string, observerIDs ...string) {
	hookMu.RLock()
	st := familyStore
	hookMu.RUnlock()
	if st == nil {
		return
	}
	keys := make([]string, 0, 2+len(observerIDs))
	if patientID != "" {
		keys = append(keys, FamilyPatientVersionKey(patientID), FamilyUserVersionKey(patientID))
	}
	for _, obsID := range observerIDs {
		if obsID != "" {
			keys = append(keys, FamilyUserVersionKey(obsID))
		}
	}
	st.BumpVersion(ctx, keys...)
}

// InvalidateFamilyUsers menaikkan versi cache overview satu atau lebih user.
func InvalidateFamilyUsers(ctx context.Context, userIDs ...string) {
	hookMu.RLock()
	st := familyStore
	hookMu.RUnlock()
	if st == nil {
		return
	}
	keys := make([]string, 0, len(userIDs))
	for _, id := range userIDs {
		if id != "" {
			keys = append(keys, FamilyUserVersionKey(id))
		}
	}
	st.BumpVersion(ctx, keys...)
}
