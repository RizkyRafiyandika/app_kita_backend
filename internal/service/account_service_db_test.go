package service_test

import (
	"app-kita/internal/authn"
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"app-kita/internal/testdb"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func setPassword(t *testing.T, db *gorm.DB, userID, password string) {
	t.Helper()
	h, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err := db.Exec(`UPDATE users SET password_hash = ?, display_name = 'Budi' WHERE id = ?`, string(h), userID).Error; err != nil {
		t.Fatalf("set password: %v", err)
	}
}

func seedSession(t *testing.T, db *gorm.DB, userID, deviceID string) string {
	t.Helper()
	id := uuid.NewString()
	if err := db.Exec(`INSERT INTO sessions (id, user_id, device_id, created_at, last_used_at) VALUES (?, ?, ?, now(), now())`,
		id, userID, deviceID).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	return id
}

// M11 (§12.6): hapus akun mencabut sesi, device, dan semua relasi; Patient yang dipantau akun
// ini diberi tahu, Observer yang memantau akun ini tidak.
func TestAccountDB_DeleteAccount(t *testing.T) {
	ctx := context.Background()
	tx := testdb.Tx(t, testdb.Open(t))

	user := testdb.User(t, tx)
	setPassword(t, tx, user, "rahasia123")
	dev := testdb.Device(t, tx, user, time.Now())
	sid := seedSession(t, tx, user, dev)

	mother := testdb.User(t, tx)  // user memantau mother
	watcher := testdb.User(t, tx) // watcher memantau user
	asObserver := testdb.Link(t, tx, mother, user, model.LinkActive, model.LevelManageLimited)
	asPatient := testdb.Link(t, tx, user, watcher, model.LinkActive, model.LevelViewBasic)
	proposalID := uuid.NewString()
	tx.Exec(`INSERT INTO edit_proposals (id, patient_id, link_id, proposed_by, item_id, field, proposed_value, expires_at)
		VALUES (?, ?, ?, ?, ?, 'STOCK_COUNT', '{"stock_count":1}', now() + interval '1 day')`,
		proposalID, mother, asObserver, user, uuid.NewString())

	svc := service.NewAccountService(repository.NewAccountRepository(tx))
	p := authn.Principal{UserID: user, SessionID: sid, DeviceID: dev}

	if err := svc.DeleteAccount(ctx, p, "salah"); !errors.Is(err, service.ErrInvalidCredentials) {
		t.Fatalf("password salah: mau ErrInvalidCredentials, dapat %v", err)
	}
	var u model.User
	tx.First(&u, "id = ?", user)
	if u.DeletedAt != nil {
		t.Fatal("password salah tidak boleh menghapus apa pun")
	}

	if err := svc.DeleteAccount(ctx, p, "rahasia123"); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}

	tx.First(&u, "id = ?", user)
	if u.DeletedAt == nil {
		t.Fatal("deleted_at harus terisi")
	}
	var sess model.Session
	tx.First(&sess, "id = ?", sid)
	if sess.RevokedAt == nil || *sess.RevokeReason != model.RevokeAccountDeleted {
		t.Fatalf("sesi harus dicabut dengan alasan account_deleted: %+v", sess)
	}
	var d model.Device
	tx.First(&d, "id = ?", dev)
	if d.IsActive {
		t.Fatal("device harus dinonaktifkan")
	}
	for _, id := range []string{asObserver, asPatient} {
		var l model.FamilyLink
		tx.First(&l, "id = ?", id)
		if l.Status != model.LinkRevoked {
			t.Fatalf("link %s harus revoked, dapat %s", id, l.Status)
		}
	}
	var prop model.EditProposal
	tx.First(&prop, "id = ?", proposalID)
	if prop.Status != model.ProposalCancelled {
		t.Fatalf("proposal pending harus cancelled, dapat %s", prop.Status)
	}

	var toMother, toWatcher int64
	tx.Model(&model.NotificationOutbox{}).Where("target_user_id = ? AND dedupe_key = ?", mother, "observer_deleted:"+asObserver).Count(&toMother)
	tx.Model(&model.NotificationOutbox{}).Where("target_user_id = ?", watcher).Count(&toWatcher)
	if toMother != 1 || toWatcher != 0 {
		t.Fatalf("hanya Patient yang dikabari: ke mother=%d ke watcher=%d", toMother, toWatcher)
	}

	// Akun yang dihapus tidak bisa login lagi.
	var email string
	tx.Raw(`SELECT email FROM users WHERE id = ?`, user).Scan(&email)
	if _, err := repository.NewAuthRepository(tx).FindUserByEmail(ctx, email); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("FindUserByEmail akun terhapus harus not found, dapat %v", err)
	}

	// Menghapus dua kali -> sesi sudah tidak berlaku.
	if err := svc.DeleteAccount(ctx, p, "rahasia123"); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("hapus ulang: mau ErrTokenInvalid, dapat %v", err)
	}
}

func TestAccountDB_PurgeAfter30Days(t *testing.T) {
	ctx := context.Background()
	tx := testdb.Tx(t, testdb.Open(t))

	old := testdb.User(t, tx)
	recent := testdb.User(t, tx)
	patient := testdb.User(t, tx)
	link := testdb.Link(t, tx, patient, old, model.LinkRevoked, model.LevelManageLimited)
	// Baris yang menunjuk user tanpa ON DELETE CASCADE harus ikut dibersihkan.
	tx.Exec(`INSERT INTO pin_attempts (id, patient_id, actor_id, succeeded) VALUES (?, ?, ?, false)`, uuid.NewString(), patient, old)
	tx.Exec(`INSERT INTO edit_proposals (id, patient_id, link_id, proposed_by, item_id, field, proposed_value, status, expires_at)
		VALUES (?, ?, ?, ?, ?, 'STOCK_COUNT', '{"stock_count":1}', 'cancelled', now())`, uuid.NewString(), patient, link, old, uuid.NewString())
	tx.Exec(`UPDATE users SET deleted_at = now() - interval '31 days' WHERE id = ?`, old)
	tx.Exec(`UPDATE users SET deleted_at = now() - interval '29 days' WHERE id = ?`, recent)

	n, err := service.NewAccountService(repository.NewAccountRepository(tx)).PurgeDeleted(ctx)
	if err != nil || n != 1 {
		t.Fatalf("mau 1 akun dihapus permanen, dapat %d err=%v", n, err)
	}
	var left int64
	tx.Model(&model.User{}).Where("id IN ?", []string{old, recent}).Count(&left)
	if left != 1 {
		t.Fatalf("hanya akun > 30 hari yang dihapus, sisa %d", left)
	}
}
