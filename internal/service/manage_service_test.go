package service_test

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"app-kita/internal/service"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// fakeManageRepo: implementasi in-memory ManageRepository untuk test tanpa DB.
type fakeManageRepo struct {
	pinHash   map[string]string // patientID -> bcrypt hash (ada = PIN aktif)
	failCount map[string]int    // "patient|actor" -> jumlah gagal dalam window
	attempts  []model.PinAttempt
	proposals map[string]*model.EditProposal
	outbox    []model.NotificationOutbox
	audits    []model.PermissionAudit
}

func newFakeManageRepo() *fakeManageRepo {
	return &fakeManageRepo{
		pinHash:   map[string]string{},
		failCount: map[string]int{},
		proposals: map[string]*model.EditProposal{},
	}
}

func (f *fakeManageRepo) Transaction(ctx context.Context, fn func(tx repository.ManageRepository) error) error {
	return fn(f)
}
func (f *fakeManageRepo) SetManagePin(ctx context.Context, patientID, hash string, now time.Time) error {
	f.pinHash[patientID] = hash
	return nil
}
func (f *fakeManageRepo) GetManagePinHashForUpdate(ctx context.Context, patientID string) (string, bool, error) {
	h, ok := f.pinHash[patientID]
	return h, ok, nil
}
func (f *fakeManageRepo) GetDisplayName(ctx context.Context, userID string) (string, error) {
	return "Budi", nil
}
func (f *fakeManageRepo) CountRecentFailedAttempts(ctx context.Context, patientID, actorID string, since time.Time) (int64, error) {
	return int64(f.failCount[patientID+"|"+actorID]), nil
}
func (f *fakeManageRepo) InsertAttempt(ctx context.Context, a *model.PinAttempt) error {
	f.attempts = append(f.attempts, *a)
	if !a.Succeeded {
		f.failCount[a.PatientID+"|"+a.ActorID]++
	}
	return nil
}
func (f *fakeManageRepo) CreateProposal(ctx context.Context, p *model.EditProposal) error {
	cp := *p
	f.proposals[p.ID] = &cp
	return nil
}
func (f *fakeManageRepo) FindProposalByID(ctx context.Context, id string) (*model.EditProposal, error) {
	if p, ok := f.proposals[id]; ok {
		cp := *p
		return &cp, nil
	}
	return nil, gorm.ErrRecordNotFound
}
func (f *fakeManageRepo) ListPendingByPatient(ctx context.Context, patientID string, now time.Time) ([]model.EditProposal, error) {
	var out []model.EditProposal
	for _, p := range f.proposals {
		if p.PatientID == patientID && p.Status == model.ProposalPending && p.ExpiresAt.After(now) {
			out = append(out, *p)
		}
	}
	return out, nil
}
func (f *fakeManageRepo) ResolveProposal(ctx context.Context, id, status string, now time.Time) (bool, error) {
	p, ok := f.proposals[id]
	if !ok || p.Status != model.ProposalPending {
		return false, nil
	}
	p.Status = status
	p.ResolvedAt = &now
	return true, nil
}
func (f *fakeManageRepo) ExpireOverdue(ctx context.Context, now time.Time) ([]model.EditProposal, error) {
	var out []model.EditProposal
	for _, p := range f.proposals {
		if p.Status == model.ProposalPending && !p.ExpiresAt.After(now) {
			p.Status = model.ProposalExpired
			p.ResolvedAt = &now
			out = append(out, *p)
		}
	}
	return out, nil
}
func (f *fakeManageRepo) InsertAudit(ctx context.Context, a *model.PermissionAudit) error {
	f.audits = append(f.audits, *a)
	return nil
}
func (f *fakeManageRepo) EnqueueOutbox(ctx context.Context, item *model.NotificationOutbox) error {
	f.outbox = append(f.outbox, *item)
	return nil
}

// linkRepoWithManage memperluas fakeLinkRepo supaya FindByID mengembalikan link MANAGE_LIMITED.
func manageLinkRepo(patientID, observerID, linkID string) *fakeLinkRepo {
	r := newFakeLinkRepo()
	obs := observerID
	r.links[linkID] = &model.FamilyLink{
		ID: linkID, PatientID: patientID, ObserverID: &obs,
		PermissionLevel: model.LevelManageLimited, Status: model.LinkActive,
	}
	return r
}

const (
	mgPatient  = "aaaaaaaa-1111-7111-8111-111111111111"
	mgObserver = "bbbbbbbb-2222-7222-8222-222222222222"
	mgLink     = "cccccccc-3333-7333-8333-333333333333"
)

func setPin(t *testing.T, mr *fakeManageRepo, patientID, pin string) {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	mr.pinHash[patientID] = string(h)
}

func proposalReq() model.CreateProposalRequest {
	return model.CreateProposalRequest{
		ID:            uuid.NewString(),
		LinkID:        mgLink,
		ItemID:        uuid.NewString(),
		Field:         model.FieldStockCount,
		ProposedValue: json.RawMessage(`{"stock_count":30}`),
		Pin:           "1234",
	}
}

func TestManage_CreateProposal_HappyPath(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	lr := manageLinkRepo(mgPatient, mgObserver, mgLink)
	svc := service.NewManageService(mr, lr)

	p, err := svc.CreateProposal(ctx, mgObserver, proposalReq())
	if err != nil {
		t.Fatalf("create proposal: %v", err)
	}
	if p.Status != model.ProposalPending {
		t.Fatalf("status = %s, mau pending", p.Status)
	}
	// Outbox ke HP Patient ter-enqueue.
	if len(mr.outbox) != 1 || mr.outbox[0].TargetUserID != mgPatient {
		t.Fatalf("outbox ke patient tidak ter-enqueue: %+v", mr.outbox)
	}
	if mr.outbox[0].DedupeKey != "proposal:"+p.ID {
		t.Fatalf("dedupe_key = %s", mr.outbox[0].DedupeKey)
	}
	d := mr.outbox[0].Payload.Data
	if d["dialog"] != "1" || d["dialog_mode"] != "proposal_decision" || d["item_id"] != p.ItemID || d["field"] != p.Field || d["proposed_value"] == "" || d["observer_name"] != "Budi" {
		t.Fatalf("data dialog proposal tidak lengkap: %+v", d)
	}
}

func TestManage_PinWrong_And_RateLimitAfter5(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	lr := manageLinkRepo(mgPatient, mgObserver, mgLink)
	svc := service.NewManageService(mr, lr)

	// 5 percobaan PIN salah -> semuanya ErrPinWrong, menambah failCount.
	for i := 1; i <= 5; i++ {
		req := proposalReq()
		req.Pin = "0000" // salah
		if err := mustProposalErr(svc, ctx, req); !errors.Is(err, service.ErrPinWrong) {
			t.Fatalf("percobaan %d harus ErrPinWrong, dapat %v", i, err)
		}
	}
	// Percobaan ke-6: diblokir rate limit SEBELUM bcrypt (ErrPinRateLimited), walau PIN benar.
	req := proposalReq()
	req.Pin = "1234" // benar, tapi harus tetap diblokir
	if err := mustProposalErr(svc, ctx, req); !errors.Is(err, service.ErrPinRateLimited) {
		t.Fatalf("percobaan ke-6 harus ErrPinRateLimited, dapat %v", err)
	}
	// Tidak ada proposal yang berhasil dibuat.
	if len(mr.proposals) != 0 {
		t.Fatalf("tidak boleh ada proposal dibuat, ada %d", len(mr.proposals))
	}
}

func TestManage_PinNotSet(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo() // tanpa setPin
	lr := manageLinkRepo(mgPatient, mgObserver, mgLink)
	svc := service.NewManageService(mr, lr)

	if err := mustProposalErr(svc, ctx, proposalReq()); !errors.Is(err, service.ErrPinNotSet) {
		t.Fatalf("tanpa PIN harus ErrPinNotSet, dapat %v", err)
	}
}

func TestManage_NonManageLinkRejected(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	// link hanya VIEW_BASIC
	lr := newFakeLinkRepo()
	obs := mgObserver
	lr.links[mgLink] = &model.FamilyLink{
		ID: mgLink, PatientID: mgPatient, ObserverID: &obs,
		PermissionLevel: model.LevelViewBasic, Status: model.LinkActive,
	}
	svc := service.NewManageService(mr, lr)

	if err := mustProposalErr(svc, ctx, proposalReq()); !errors.Is(err, service.ErrNotManageLink) {
		t.Fatalf("VIEW_BASIC tidak boleh mengajukan, dapat %v", err)
	}
}

func TestManage_Resolve_OnlyByPatient(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	lr := manageLinkRepo(mgPatient, mgObserver, mgLink)
	svc := service.NewManageService(mr, lr)

	p, err := svc.CreateProposal(ctx, mgObserver, proposalReq())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Orang lain mencoba resolve -> forbidden.
	if err := svc.Resolve(ctx, "99999999-9999-7999-8999-999999999999", p.ID, model.ProposalApplied); !errors.Is(err, service.ErrProposalForbid) {
		t.Fatalf("resolve oleh non-patient harus ErrProposalForbid, dapat %v", err)
	}
	// Patient apply -> sukses.
	if err := svc.Resolve(ctx, mgPatient, p.ID, model.ProposalApplied); err != nil {
		t.Fatalf("patient apply: %v", err)
	}
	if mr.proposals[p.ID].Status != model.ProposalApplied {
		t.Fatalf("status setelah apply = %s", mr.proposals[p.ID].Status)
	}
}

func TestManage_Resolve_ExpiredBecomesExpiredNotApplied(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	lr := manageLinkRepo(mgPatient, mgObserver, mgLink)
	svc := service.NewManageService(mr, lr)

	p, err := svc.CreateProposal(ctx, mgObserver, proposalReq())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Paksa kedaluwarsa.
	mr.proposals[p.ID].ExpiresAt = time.Now().Add(-time.Minute)

	if err := svc.Resolve(ctx, mgPatient, p.ID, model.ProposalApplied); !errors.Is(err, service.ErrProposalState) {
		t.Fatalf("apply setelah expired harus ErrProposalState, dapat %v", err)
	}
	if mr.proposals[p.ID].Status != model.ProposalExpired {
		t.Fatalf("proposal kedaluwarsa harus jadi 'expired', dapat %s", mr.proposals[p.ID].Status)
	}
}

func mustProposalErr(svc service.ManageService, ctx context.Context, req model.CreateProposalRequest) error {
	_, err := svc.CreateProposal(ctx, mgObserver, req)
	return err
}

func TestManage_ProposedValue_ValidatedPerField(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	svc := service.NewManageService(mr, manageLinkRepo(mgPatient, mgObserver, mgLink))

	good := map[string]struct{ in, want string }{
		model.FieldScheduleTimes: {`{"times":["19:00","07:00"]}`, `{"times":["07:00","19:00"]}`},
		model.FieldDosageNote:    {`{"dosage_note":"  1 tablet sesudah makan "}`, `{"dosage_note":"1 tablet sesudah makan"}`},
		model.FieldStockCount:    {`{"stock_count":0}`, `{"stock_count":0}`},
	}
	for field, tc := range good {
		req := proposalReq()
		req.Field, req.ProposedValue = field, json.RawMessage(tc.in)
		p, err := svc.CreateProposal(ctx, mgObserver, req)
		if err != nil {
			t.Fatalf("%s %s harus sah: %v", field, tc.in, err)
		}
		if string(p.ProposedValue) != tc.want {
			t.Fatalf("%s disimpan %s, mau bentuk rapi %s", field, p.ProposedValue, tc.want)
		}
	}

	bad := []struct{ field, value string }{
		{model.FieldScheduleTimes, `{"times":[]}`},
		{model.FieldScheduleTimes, `{"times":["7:00"]}`},
		{model.FieldScheduleTimes, `{"times":["07:00","07:00"]}`},
		{model.FieldScheduleTimes, `["07:00"]`},
		{model.FieldDosageNote, `{"dosage_note":"   "}`},
		{model.FieldDosageNote, `{"note":"x"}`},
		{model.FieldStockCount, `{"stock_count":-1}`},
		{model.FieldStockCount, `{"stock_count":2.5}`},
		{model.FieldStockCount, `{"stock_count":10000}`},
		{model.FieldStockCount, `{"stock_count":5,"name":"Amlodipine"}`}, // P4: tidak ada field lain
	}
	for _, tc := range bad {
		req := proposalReq()
		req.Field, req.ProposedValue = tc.field, json.RawMessage(tc.value)
		if _, err := svc.CreateProposal(ctx, mgObserver, req); !errors.Is(err, service.ErrValidation) {
			t.Fatalf("%s %s harus ditolak, dapat %v", tc.field, tc.value, err)
		}
	}
}

// Respons 202 hilang lalu klien mengirim ulang id yang sama: proposal yang sama dikembalikan,
// tanpa PIN dicek lagi dan tanpa proposal ganda.
func TestManage_CreateProposal_IdempotentRetry(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	svc := service.NewManageService(mr, manageLinkRepo(mgPatient, mgObserver, mgLink))

	req := proposalReq()
	first, err := svc.CreateProposal(ctx, mgObserver, req)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	req.Pin = "salah"
	again, err := svc.CreateProposal(ctx, mgObserver, req)
	if err != nil || again.ID != first.ID {
		t.Fatalf("retry harus mengembalikan proposal yang sama: %+v err=%v", again, err)
	}
	if len(mr.proposals) != 1 || len(mr.attempts) != 1 || len(mr.outbox) != 1 {
		t.Fatalf("retry tidak boleh menulis apa pun: proposals=%d attempts=%d outbox=%d",
			len(mr.proposals), len(mr.attempts), len(mr.outbox))
	}
}

// M10: keputusan Patient masuk audit dan dikabarkan ke Penanggung Jawab.
func TestManage_Resolve_AuditsAndNotifiesProposer(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	svc := service.NewManageService(mr, manageLinkRepo(mgPatient, mgObserver, mgLink))

	p, _ := svc.CreateProposal(ctx, mgObserver, proposalReq())
	if err := svc.Resolve(ctx, mgPatient, p.ID, model.ProposalRejected); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if len(mr.audits) != 1 || mr.audits[0].Action != model.AuditProposalRejected ||
		mr.audits[0].ProposalID == nil || *mr.audits[0].ProposalID != p.ID || *mr.audits[0].ActorID != mgPatient {
		t.Fatalf("audit keputusan salah: %+v", mr.audits)
	}
	last := mr.outbox[len(mr.outbox)-1]
	if last.TargetUserID != mgObserver || last.Payload.Data["status"] != model.ProposalRejected {
		t.Fatalf("pengusul harus dikabari hasilnya: %+v", last)
	}
	if last.Payload.Data["dialog"] != "1" || last.Payload.Data["dialog_mode"] != "info" || last.Payload.Data["dialog_badge"] != "Ditolak" {
		t.Fatalf("metadata dialog hasil proposal salah: %+v", last.Payload.Data)
	}
}

func TestManage_ExpireOverdue(t *testing.T) {
	ctx := context.Background()
	mr := newFakeManageRepo()
	setPin(t, mr, mgPatient, "1234")
	svc := service.NewManageService(mr, manageLinkRepo(mgPatient, mgObserver, mgLink))

	p, _ := svc.CreateProposal(ctx, mgObserver, proposalReq())
	mr.proposals[p.ID].ExpiresAt = time.Now().Add(-time.Minute)

	n, err := svc.ExpireOverdue(ctx)
	if err != nil || n != 1 {
		t.Fatalf("mau 1 proposal kedaluwarsa, dapat %d err=%v", n, err)
	}
	if mr.proposals[p.ID].Status != model.ProposalExpired {
		t.Fatalf("status = %s, mau expired (bukan applied)", mr.proposals[p.ID].Status)
	}
	if len(mr.audits) != 1 || mr.audits[0].Action != model.AuditProposalExpired || mr.audits[0].ActorID != nil {
		t.Fatalf("kedaluwarsa harus diaudit tanpa aktor: %+v", mr.audits)
	}
}
