package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// fakeLinkRepo adalah repo in-memory untuk menguji logika FamilyLinkService tanpa DB.
// Transaction cukup memanggil fn dengan dirinya sendiri (tidak ada isolasi nyata yang perlu
// diuji di level ini -- itu diuji di repo test terhadap Postgres).
type fakeLinkRepo struct {
	links     map[string]*model.FamilyLink
	audits    []model.PermissionAudit
	outbox    []model.NotificationOutbox
	cancelled []string // link_id yang proposal pending-nya dibatalkan
}

// fakeUsers: nama tampilan dan status PIN per user id.
type fakeUsers struct {
	names map[string]string
	pins  map[string]bool
}

func newFakeUsers() *fakeUsers {
	return &fakeUsers{names: map[string]string{}, pins: map[string]bool{}}
}
func (f *fakeUsers) FindByID(ctx context.Context, id string) (*model.User, error) {
	return &model.User{ID: id, DisplayName: f.names[id]}, nil
}
func (f *fakeUsers) DisplayName(ctx context.Context, id string) (string, error) {
	return f.names[id], nil
}
func (f *fakeUsers) HasManagePin(ctx context.Context, id string) (bool, error) {
	return f.pins[id], nil
}
func (f *fakeUsers) MarkAlertsRead(ctx context.Context, id string, at time.Time) error {
	return nil
}

func newFakeLinkRepo() *fakeLinkRepo {
	return &fakeLinkRepo{links: map[string]*model.FamilyLink{}}
}

func (f *fakeLinkRepo) Transaction(ctx context.Context, fn func(tx repository.FamilyLinkRepository) error) error {
	return fn(f)
}
func (f *fakeLinkRepo) Create(ctx context.Context, l *model.FamilyLink) error {
	cp := *l
	f.links[l.ID] = &cp
	return nil
}
func (f *fakeLinkRepo) FindByID(ctx context.Context, id string) (*model.FamilyLink, error) {
	if l, ok := f.links[id]; ok {
		cp := *l
		return &cp, nil
	}
	return nil, gorm.ErrRecordNotFound
}
func (f *fakeLinkRepo) FindPendingByCodeHash(ctx context.Context, hash string) (*model.FamilyLink, error) {
	for _, l := range f.links {
		if l.InviteCodeHash != nil && *l.InviteCodeHash == hash && l.Status == model.LinkPending {
			cp := *l
			return &cp, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}
func (f *fakeLinkRepo) FindActiveLink(ctx context.Context, patientID, observerID string) (*model.FamilyLink, error) {
	for _, l := range f.links {
		if l.PatientID == patientID && l.ObserverID != nil && *l.ObserverID == observerID && l.Status == model.LinkActive {
			cp := *l
			return &cp, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}
func (f *fakeLinkRepo) Update(ctx context.Context, l *model.FamilyLink) error {
	cp := *l
	f.links[l.ID] = &cp
	return nil
}
func (f *fakeLinkRepo) ListObserverViews(ctx context.Context, patientID string) ([]model.ObserverView, error) {
	var out []model.ObserverView
	for _, l := range f.links {
		if l.PatientID == patientID {
			v := model.ObserverView{LinkID: l.ID, PermissionLevel: l.PermissionLevel, Status: l.Status}
			if l.ObserverID != nil {
				v.ObserverID = *l.ObserverID
			}
			out = append(out, v)
		}
	}
	return out, nil
}
func (f *fakeLinkRepo) ListObservedViews(ctx context.Context, observerID string) ([]model.ObservedPatientView, error) {
	return nil, nil
}
func (f *fakeLinkRepo) TouchLastViewed(ctx context.Context, linkID string, now time.Time) error {
	return nil
}
func (f *fakeLinkRepo) EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error {
	f.outbox = append(f.outbox, *item)
	return nil
}
func (f *fakeLinkRepo) InsertAudit(ctx context.Context, a *model.PermissionAudit) error {
	f.audits = append(f.audits, *a)
	return nil
}

func (f *fakeLinkRepo) FindActiveObserverIDs(ctx context.Context, patientID string) ([]string, error) {
	var ids []string
	for _, l := range f.links {
		if l.PatientID == patientID && l.Status == model.LinkActive && l.ObserverID != nil {
			ids = append(ids, *l.ObserverID)
		}
	}
	return ids, nil
}

func (f *fakeLinkRepo) FindActiveObservers(ctx context.Context, patientID string) ([]model.ActiveObserver, error) {
	var rows []model.ActiveObserver
	for _, l := range f.links {
		if l.PatientID == patientID && l.Status == model.LinkActive && l.ObserverID != nil {
			rows = append(rows, model.ActiveObserver{
				LinkID:            l.ID,
				ObserverID:        *l.ObserverID,
				PermissionLevel:   l.PermissionLevel,
				MutedWhileOffline: l.MutedWhileOffline,
			})
		}
	}
	return rows, nil
}

func (f *fakeLinkRepo) SetMutedWhileOffline(ctx context.Context, linkID string, muted bool) error {
	if l, ok := f.links[linkID]; ok {
		l.MutedWhileOffline = muted
	}
	return nil
}

func (f *fakeLinkRepo) CancelPendingProposalsByLink(ctx context.Context, linkID string, now time.Time) error {
	f.cancelled = append(f.cancelled, linkID)
	return nil
}

func (f *fakeLinkRepo) countAudits(action string) int {
	n := 0
	for _, a := range f.audits {
		if a.Action == action {
			n++
		}
	}
	return n
}

const (
	patientA  = "11111111-1111-7111-8111-111111111111"
	observerB = "22222222-2222-7222-8222-222222222222"
)

func TestFamilyLink_HappyPath_InviteClaimApprove(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv, err := svc.Invite(ctx, patientA)
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	if len(inv.Code) != 8 {
		t.Fatalf("kode harus 8 karakter, dapat %q", inv.Code)
	}

	// Observer klaim dengan kode -> status 'claimed', BELUM aktif (no auto-approve).
	link, err := svc.Claim(ctx, observerB, inv.Code)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if link.Status != model.LinkClaimed {
		t.Fatalf("setelah claim status = %q, mau claimed (no auto-approve)", link.Status)
	}

	// Sebelum approve, Observer belum berhak baca.
	if _, err := svc.Authorize(ctx, patientA, observerB); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("sebelum approve Authorize harus forbidden, dapat %v", err)
	}

	// Patient approve -> active.
	if err := svc.Approve(ctx, patientA, link.LinkID); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if _, err := svc.Authorize(ctx, patientA, observerB); err != nil {
		t.Fatalf("setelah approve Authorize harus lolos, dapat %v", err)
	}

	// Audit terekam.
	if repo.countAudits(model.AuditInvite) != 1 || repo.countAudits(model.AuditClaim) != 1 || repo.countAudits(model.AuditApprove) != 1 {
		t.Fatalf("audit kurang: %+v", repo.audits)
	}
}

func TestFamilyLink_CodeReuseRejected(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv, _ := svc.Invite(ctx, patientA)
	if _, err := svc.Claim(ctx, observerB, inv.Code); err != nil {
		t.Fatalf("claim pertama: %v", err)
	}
	// Kode sudah terbakar (hash dihapus); klaim kedua dengan kode sama -> invalid.
	if _, err := svc.Claim(ctx, "33333333-3333-7333-8333-333333333333", inv.Code); !errors.Is(err, service.ErrInviteInvalid) {
		t.Fatalf("klaim ulang kode harus ErrInviteInvalid, dapat %v", err)
	}
}

func TestFamilyLink_ExpiredCode(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv, _ := svc.Invite(ctx, patientA)
	// Paksa kedaluwarsa dengan memundurkan expires_at pada baris di repo.
	for _, l := range repo.links {
		past := time.Now().Add(-time.Minute)
		l.ExpiresAt = &past
	}
	if _, err := svc.Claim(ctx, observerB, inv.Code); !errors.Is(err, service.ErrInviteExpired) {
		t.Fatalf("kode kedaluwarsa harus ErrInviteExpired, dapat %v", err)
	}
}

func TestFamilyLink_CannotLinkToSelf(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv, _ := svc.Invite(ctx, patientA)
	if _, err := svc.Claim(ctx, patientA, inv.Code); !errors.Is(err, service.ErrSelfLink) {
		t.Fatalf("klaim kode sendiri harus ErrSelfLink, dapat %v", err)
	}
}

func TestFamilyLink_RevokeIsImmediate(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv, _ := svc.Invite(ctx, patientA)
	link, _ := svc.Claim(ctx, observerB, inv.Code)
	if err := svc.Approve(ctx, patientA, link.LinkID); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// Aktif -> Authorize lolos.
	if _, err := svc.Authorize(ctx, patientA, observerB); err != nil {
		t.Fatalf("sebelum revoke harus lolos: %v", err)
	}

	// Revoke -> Authorize langsung forbidden (seketika, tanpa menunggu token).
	if err := svc.Revoke(ctx, patientA, link.LinkID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := svc.Authorize(ctx, patientA, observerB); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("setelah revoke Authorize HARUS forbidden seketika, dapat %v", err)
	}
}

func TestFamilyLink_ApproveOnlyByOwner(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv, _ := svc.Invite(ctx, patientA)
	link, _ := svc.Claim(ctx, observerB, inv.Code)

	// Orang lain (bukan patient pemilik) mencoba approve -> forbidden.
	if err := svc.Approve(ctx, "99999999-9999-7999-8999-999999999999", link.LinkID); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("approve oleh non-pemilik harus ErrLinkForbidden, dapat %v", err)
	}
}

// L8 + M9: kode diketik huruf kecil dengan spasi tetap diterima, dan Patient diberi tahu.
func TestFamilyLink_Claim_NormalizesCodeAndNotifiesPatient(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	users := newFakeUsers()
	users.names[observerB] = "Budi"
	users.names[patientA] = "Ibu"
	svc := service.NewFamilyLinkService(repo, users)

	inv, _ := svc.Invite(ctx, patientA)
	typed := strings.ToLower(inv.Code[:4]) + " " + strings.ToLower(inv.Code[4:])
	res, err := svc.Claim(ctx, observerB, typed)
	if err != nil {
		t.Fatalf("klaim kode yang diketik huruf kecil + spasi harus lolos: %v", err)
	}
	if res.PatientID != patientA || res.PatientName != "Ibu" {
		t.Fatalf("balasan klaim harus menyebut patient: %+v", res)
	}
	if len(repo.outbox) != 1 || repo.outbox[0].TargetUserID != patientA ||
		repo.outbox[0].Payload.Data["type"] != "link_claimed" || !strings.HasPrefix(repo.outbox[0].Payload.Body, "Budi ingin memantau jadwal obat kamu") {
		t.Fatalf("Patient harus diberi tahu lewat outbox: %+v", repo.outbox)
	}
	if repo.outbox[0].Payload.Data["dialog"] != "1" || repo.outbox[0].Payload.Data["dialog_mode"] != "link_approval" {
		t.Fatalf("metadata dialog link_claimed tidak lengkap: %+v", repo.outbox[0].Payload.Data)
	}
}

// L7: Observer yang sudah memantau tidak bisa mengklaim lagi, dan kodenya tidak terbakar.
func TestFamilyLink_Claim_AlreadyMonitored(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv1, _ := svc.Invite(ctx, patientA)
	res, _ := svc.Claim(ctx, observerB, inv1.Code)
	if err := svc.Approve(ctx, patientA, res.LinkID); err != nil {
		t.Fatalf("approve: %v", err)
	}

	inv2, _ := svc.Invite(ctx, patientA)
	if _, err := svc.Claim(ctx, observerB, inv2.Code); !errors.Is(err, service.ErrAlreadyMonitored) {
		t.Fatalf("mau ErrAlreadyMonitored, dapat %v", err)
	}
	if repo.links[inv2.LinkID].Status != model.LinkPending || repo.links[inv2.LinkID].InviteCodeHash == nil {
		t.Fatal("kode kedua tidak boleh terbakar oleh klaim yang ditolak")
	}
}

func TestFamilyLink_ApproveAndSetLevel_EnqueueSilentObserverRefresh(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	inv, _ := svc.Invite(ctx, patientA)
	res, _ := svc.Claim(ctx, observerB, inv.Code)
	before := len(repo.outbox)

	if err := svc.Approve(ctx, patientA, res.LinkID); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if len(repo.outbox) != before+1 {
		t.Fatalf("approve harus mengirim silent refresh ke observer, outbox=%d", len(repo.outbox))
	}
	appr := repo.outbox[len(repo.outbox)-1]
	if appr.TargetUserID != observerB || appr.Payload.Title != "" || appr.Payload.Body != "" ||
		appr.Payload.Data["refresh"] != "family_and_observed" || appr.Payload.Data["patient_id"] != patientA {
		t.Fatalf("payload silent refresh approve salah: %+v", appr)
	}

	if err := svc.SetLevel(ctx, patientA, res.LinkID, model.LevelViewFull); err != nil {
		t.Fatalf("set level: %v", err)
	}
	if len(repo.outbox) != before+2 {
		t.Fatalf("set level harus mengirim silent refresh ke observer, outbox=%d", len(repo.outbox))
	}
	lvl := repo.outbox[len(repo.outbox)-1]
	if lvl.TargetUserID != observerB || lvl.Payload.Title != "" || lvl.Payload.Data["refresh"] != "family_and_observed" {
		t.Fatalf("payload silent refresh set level salah: %+v", lvl)
	}
}

func TestFamilyLink_SetLevel(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	users := newFakeUsers()
	svc := service.NewFamilyLinkService(repo, users)

	inv, _ := svc.Invite(ctx, patientA)
	res, _ := svc.Claim(ctx, observerB, inv.Code)
	_ = svc.Approve(ctx, patientA, res.LinkID)

	if err := svc.SetLevel(ctx, patientA, res.LinkID, "ADMIN"); !errors.Is(err, service.ErrValidation) {
		t.Fatalf("level tak dikenal harus ErrValidation, dapat %v", err)
	}
	if err := svc.SetLevel(ctx, patientA, res.LinkID, model.LevelViewFull); err != nil {
		t.Fatalf("naik ke VIEW_FULL: %v", err)
	}
	// L9: MANAGE_LIMITED mensyaratkan PIN aktif.
	if err := svc.SetLevel(ctx, patientA, res.LinkID, model.LevelManageLimited); !errors.Is(err, service.ErrPinNotSet) {
		t.Fatalf("tanpa PIN harus ErrPinNotSet, dapat %v", err)
	}
	users.pins[patientA] = true
	if err := svc.UpgradeToManage(ctx, patientA, res.LinkID); err != nil {
		t.Fatalf("upgrade dengan PIN aktif: %v", err)
	}
	// Turun dari MANAGE_LIMITED: proposal pending link ini dibatalkan (§12.6).
	if err := svc.SetLevel(ctx, patientA, res.LinkID, model.LevelViewBasic); err != nil {
		t.Fatalf("turun ke VIEW_BASIC: %v", err)
	}
	if len(repo.cancelled) != 1 || repo.cancelled[0] != res.LinkID {
		t.Fatalf("turun level harus membatalkan proposal pending, dapat %v", repo.cancelled)
	}
	if repo.countAudits(model.AuditChangeLevel) != 3 {
		t.Fatalf("tiap perubahan level harus diaudit, dapat %d", repo.countAudits(model.AuditChangeLevel))
	}
	// Bukan pemilik.
	if err := svc.SetLevel(ctx, observerB, res.LinkID, model.LevelViewFull); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("observer tidak boleh mengubah level, dapat %v", err)
	}
}

func TestFamilyLink_Leave_ObserverCanUnlinkActiveAndClaimed(t *testing.T) {
	ctx := context.Background()
	repo := newFakeLinkRepo()
	svc := service.NewFamilyLinkService(repo, newFakeUsers())

	// 1. Relasi aktif: hanya Observer yang boleh Leave.
	inv1, _ := svc.Invite(ctx, patientA)
	res1, _ := svc.Claim(ctx, observerB, inv1.Code)
	if err := svc.Approve(ctx, patientA, res1.LinkID); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if err := svc.Leave(ctx, patientA, res1.LinkID); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("patient tidak boleh memanggil Leave, dapat %v", err)
	}
	beforeOutbox := len(repo.outbox)
	if err := svc.Leave(ctx, observerB, res1.LinkID); err != nil {
		t.Fatalf("observer leave active: %v", err)
	}
	if _, err := svc.Authorize(ctx, patientA, observerB); !errors.Is(err, service.ErrLinkForbidden) {
		t.Fatalf("setelah leave Authorize harus forbidden seketika, dapat %v", err)
	}
	if len(repo.cancelled) != 1 || repo.cancelled[0] != res1.LinkID {
		t.Fatalf("leave harus membatalkan proposal pending, dapat %v", repo.cancelled)
	}
	if repo.countAudits(model.AuditLeave) != 1 {
		t.Fatalf("audit leave harus tercatat 1x, dapat %d", repo.countAudits(model.AuditLeave))
	}
	if len(repo.outbox) != beforeOutbox+1 || repo.outbox[len(repo.outbox)-1].TargetUserID != patientA {
		t.Fatalf("leave harus mengirim silent refresh ke patient, outbox=%+v", repo.outbox)
	}
	// Leave kedua kali -> ErrLinkWrongState.
	if err := svc.Leave(ctx, observerB, res1.LinkID); !errors.Is(err, service.ErrLinkWrongState) {
		t.Fatalf("leave ulang harus ErrLinkWrongState, dapat %v", err)
	}

	// 2. Relasi masih claimed: Observer bisa membatalkan permintaan.
	inv2, _ := svc.Invite(ctx, patientA)
	res2, _ := svc.Claim(ctx, observerB, inv2.Code)
	if err := svc.Leave(ctx, observerB, res2.LinkID); err != nil {
		t.Fatalf("observer batal klaim: %v", err)
	}
	if repo.links[res2.LinkID].Status != model.LinkRevoked {
		t.Fatalf("status setelah batal klaim harus revoked, dapat %s", repo.links[res2.LinkID].Status)
	}
}
