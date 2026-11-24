package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// fakeAuthRepo menyimpan semuanya di map. Setiap Find mengembalikan salinan, meniru DB:
// mengubah hasil query tidak mengubah data tersimpan.
type fakeAuthRepo struct {
	users     map[string]*model.User
	devices   map[string]*model.Device
	sessions  map[string]*model.Session
	refresh   map[string]*model.RefreshToken
	transfers map[string]*model.DeviceTransfer
	packages  map[string]*model.DeviceTransferPackage
	outbox    []*model.NotificationOutbox
	otps      map[string]*model.EmailOTP
	emails    []*model.EmailMessage
}

func newFakeAuthRepo() *fakeAuthRepo {
	return &fakeAuthRepo{
		users:     map[string]*model.User{},
		devices:   map[string]*model.Device{},
		sessions:  map[string]*model.Session{},
		refresh:   map[string]*model.RefreshToken{},
		transfers: map[string]*model.DeviceTransfer{},
		packages:  map[string]*model.DeviceTransferPackage{},
		otps:      map[string]*model.EmailOTP{},
	}
}

func (f *fakeAuthRepo) Transaction(_ context.Context, fn func(tx repository.AuthRepository) error) error {
	return fn(f)
}

func (f *fakeAuthRepo) CreateUser(_ context.Context, u *model.User) error {
	for _, existing := range f.users {
		if existing.Email == u.Email {
			return gorm.ErrDuplicatedKey
		}
		if u.Username != nil && existing.Username != nil &&
			strings.EqualFold(*existing.Username, *u.Username) {
			return gorm.ErrDuplicatedKey
		}
	}
	c := *u
	f.users[u.ID] = &c
	return nil
}

func (f *fakeAuthRepo) FindUserByEmail(_ context.Context, email string) (*model.User, error) {
	for _, u := range f.users {
		if u.Email == email && u.DeletedAt == nil {
			c := *u
			return &c, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) FindUserByIdentifier(_ context.Context, identifier string) (*model.User, error) {
	for _, u := range f.users {
		if u.DeletedAt != nil {
			continue
		}
		if u.Email == identifier ||
			(u.Username != nil && strings.EqualFold(*u.Username, identifier)) {
			c := *u
			return &c, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) FindUserByID(_ context.Context, id string) (*model.User, error) {
	if u, ok := f.users[id]; ok {
		c := *u
		return &c, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) AttachDevice(_ context.Context, d *model.Device) error {
	if existing, ok := f.devices[d.ID]; ok {
		existing.UserID, existing.AppVersion, existing.IsActive, existing.LastSeenAt = d.UserID, d.AppVersion, d.IsActive, d.LastSeenAt
		return nil
	}
	c := *d
	f.devices[d.ID] = &c
	return nil
}

func (f *fakeAuthRepo) DetachDevice(_ context.Context, id string) error {
	if d, ok := f.devices[id]; ok {
		d.FCMToken, d.IsActive = nil, false
	}
	return nil
}

func (f *fakeAuthRepo) DetachUserDevices(_ context.Context, userID string) error {
	for _, d := range f.devices {
		if d.UserID == userID {
			d.FCMToken, d.IsActive = nil, false
		}
	}
	return nil
}

func (f *fakeAuthRepo) OtherActiveDevices(_ context.Context, userID, except string) ([]string, error) {
	var ids []string
	for _, d := range f.devices {
		if d.UserID == userID && d.IsActive && d.ID != except {
			ids = append(ids, d.ID)
		}
	}
	return ids, nil
}

func (f *fakeAuthRepo) SetDeviceActive(_ context.Context, id string) error {
	if d, ok := f.devices[id]; ok {
		d.IsActive = true
	}
	return nil
}

func (f *fakeAuthRepo) CreateSession(_ context.Context, s *model.Session) error {
	for _, existing := range f.sessions {
		// Meniru idx_session_active_device.
		if existing.DeviceID == s.DeviceID && existing.RevokedAt == nil {
			return gorm.ErrDuplicatedKey
		}
	}
	c := *s
	f.sessions[s.ID] = &c
	return nil
}

func (f *fakeAuthRepo) FindSessionByID(_ context.Context, id string) (*model.Session, error) {
	if s, ok := f.sessions[id]; ok {
		c := *s
		return &c, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) FindSessionForUpdate(ctx context.Context, id string) (*model.Session, error) {
	return f.FindSessionByID(ctx, id)
}

func (f *fakeAuthRepo) TouchSession(_ context.Context, id string, now time.Time) error {
	f.sessions[id].LastUsedAt = now
	return nil
}

func (f *fakeAuthRepo) RevokeSession(_ context.Context, id, reason string, now time.Time) error {
	f.revokeWhere(func(s *model.Session) bool { return s.ID == id }, reason, now)
	return nil
}

func (f *fakeAuthRepo) RevokeDeviceSessions(_ context.Context, deviceID, reason string, now time.Time) error {
	f.revokeWhere(func(s *model.Session) bool { return s.DeviceID == deviceID }, reason, now)
	return nil
}

func (f *fakeAuthRepo) RevokeUserSessions(_ context.Context, userID, reason string, now time.Time) error {
	f.revokeWhere(func(s *model.Session) bool { return s.UserID == userID }, reason, now)
	return nil
}

func (f *fakeAuthRepo) revokeWhere(match func(*model.Session) bool, reason string, now time.Time) {
	for _, s := range f.sessions {
		if match(s) && s.RevokedAt == nil {
			at, why := now, reason
			s.RevokedAt, s.RevokeReason = &at, &why
		}
	}
}

func (f *fakeAuthRepo) CreateRefreshToken(_ context.Context, rt *model.RefreshToken) error {
	c := *rt
	f.refresh[rt.ID] = &c
	return nil
}

func (f *fakeAuthRepo) FindRefreshTokenForUpdate(_ context.Context, hash string) (*model.RefreshToken, error) {
	for _, rt := range f.refresh {
		if rt.TokenHash == hash {
			c := *rt
			return &c, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (f *fakeAuthRepo) MarkRefreshTokenUsed(_ context.Context, id string, now time.Time) error {
	at := now
	f.refresh[id].UsedAt = &at
	return nil
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

const (
	testEmail    = "budi@example.com"
	testPassword = "rahasia123"
	phoneA       = "0192b3c4-aaaa-7000-8000-00000000000a"
	phoneB       = "0192b3c4-bbbb-7000-8000-00000000000b"
)

var ctx = context.Background()

type testEnv struct {
	svc      AuthService
	repo     *fakeAuthRepo
	clock    *fakeClock
	verifier *authn.JWTVerifier
}

func newTestAuth(t *testing.T) *testEnv {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	repo := newFakeAuthRepo()
	clock := &fakeClock{t: time.Date(2026, 9, 25, 10, 0, 0, 0, time.UTC)}
	signer := authn.NewSigner(key, authn.Options{Issuer: "test", Audience: "test", Now: clock.Now})
	return &testEnv{
		// MinCost supaya test cepat; production memakai cost 12.
		svc:      NewAuthService(repo, signer, AuthConfig{BcryptCost: bcrypt.MinCost, Now: clock.Now}),
		repo:     repo,
		clock:    clock,
		verifier: signer.Verifier(),
	}
}

func (e *testEnv) register(t *testing.T, deviceID string) *model.AuthResponse {
	t.Helper()
	resp, err := e.svc.Register(ctx, deviceID, &model.RegisterRequest{Email: testEmail, Password: testPassword})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	return resp
}

func (e *testEnv) login(t *testing.T, deviceID string) *model.AuthResponse {
	t.Helper()
	resp, err := e.svc.Login(ctx, deviceID, &model.LoginRequest{Email: testEmail, Password: testPassword})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	return resp
}

func (e *testEnv) refresh(refreshToken, deviceID string) (*model.TokenPair, error) {
	return e.svc.Refresh(ctx, deviceID, &model.RefreshRequest{RefreshToken: refreshToken})
}

// principal memverifikasi access token seperti yang dilakukan middleware.
func (e *testEnv) principal(t *testing.T, accessToken string) authn.Principal {
	t.Helper()
	p, err := e.verifier.Verify(ctx, accessToken)
	if err != nil {
		t.Fatalf("verifikasi access token: %v", err)
	}
	return p
}

func (e *testEnv) session(t *testing.T, accessToken string) *model.Session {
	t.Helper()
	s, ok := e.repo.sessions[e.principal(t, accessToken).SessionID]
	if !ok {
		t.Fatal("sesi dari access token tidak ada di repo")
	}
	return s
}

func assertErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("err = %v, mau %v", got, want)
	}
}

func assertRevoked(t *testing.T, s *model.Session, reason string) {
	t.Helper()
	if s.RevokeReason == nil || *s.RevokeReason != reason {
		t.Errorf("revoke_reason = %v, mau %q", s.RevokeReason, reason)
	}
}

func TestRegister_Validation(t *testing.T) {
	cases := map[string]struct {
		deviceID string
		req      model.RegisterRequest
	}{
		"email kosong":         {phoneA, model.RegisterRequest{Email: "", Password: testPassword}},
		"email dengan nama":    {phoneA, model.RegisterRequest{Email: "Budi <budi@example.com>", Password: testPassword}},
		"password pendek":      {phoneA, model.RegisterRequest{Email: testEmail, Password: "1234567"}},
		"password > 72 byte":   {phoneA, model.RegisterRequest{Email: testEmail, Password: strings.Repeat("a", 73)}},
		"device_id bukan UUID": {"hp-budi", model.RegisterRequest{Email: testEmail, Password: testPassword}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newTestAuth(t).svc.Register(ctx, tc.deviceID, &tc.req)
			assertErr(t, err, ErrValidation)
		})
	}
}

func TestRegister_EmailIsCaseInsensitive(t *testing.T) {
	e := newTestAuth(t)

	resp, err := e.svc.Register(ctx, phoneA, &model.RegisterRequest{Email: " Budi@Example.COM ", Password: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	if resp.User.Email != testEmail {
		t.Errorf("email tersimpan %q, mau %q", resp.User.Email, testEmail)
	}

	_, err = e.svc.Register(ctx, phoneB, &model.RegisterRequest{Email: testEmail, Password: testPassword})
	assertErr(t, err, ErrEmailTaken)
}

func TestRegister_IssuesTokensAndStoresOnlyHashes(t *testing.T) {
	e := newTestAuth(t)
	resp := e.register(t, phoneA)

	user := e.repo.users[resp.User.ID]
	if user.PasswordHash == testPassword || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(testPassword)) != nil {
		t.Error("password harus disimpan sebagai bcrypt hash")
	}

	// Access token adalah JWT yang membawa identitas sesi; tidak ada yang disimpan untuknya.
	p := e.principal(t, resp.AccessToken)
	if p.UserID != resp.User.ID || p.DeviceID != phoneA {
		t.Errorf("principal = %+v", p)
	}
	if _, ok := e.repo.sessions[p.SessionID]; !ok {
		t.Error("klaim sid harus menunjuk sesi yang tersimpan")
	}

	for _, rt := range e.repo.refresh {
		if rt.TokenHash != hashToken(resp.RefreshToken) {
			t.Error("refresh token harus tersimpan sebagai SHA-256")
		}
	}
	if d := e.repo.devices[phoneA]; d == nil || d.UserID != resp.User.ID || !d.IsActive {
		t.Errorf("device tidak terikat ke user: %+v", d)
	}
	if resp.TokenType != "Bearer" || resp.ExpiresIn != 900 {
		t.Errorf("token_type=%q expires_in=%d", resp.TokenType, resp.ExpiresIn)
	}
}

func TestLogin_SameErrorForUnknownEmailAndWrongPassword(t *testing.T) {
	e := newTestAuth(t)
	e.register(t, phoneA)

	_, err := e.svc.Login(ctx, phoneA, &model.LoginRequest{Email: testEmail, Password: "salah-total"})
	assertErr(t, err, ErrInvalidCredentials)

	_, err = e.svc.Login(ctx, phoneA, &model.LoginRequest{Email: "siapa@example.com", Password: testPassword})
	assertErr(t, err, ErrInvalidCredentials)
}

func TestLogin_SameDeviceReplacesOldSession(t *testing.T) {
	e := newTestAuth(t)
	first := e.register(t, phoneA)
	second := e.login(t, phoneA)

	assertErr(t, e.svc.CheckSession(ctx, e.principal(t, first.AccessToken).SessionID), authn.ErrTokenInvalid)
	_, err := e.refresh(first.RefreshToken, phoneA)
	assertErr(t, err, authn.ErrTokenInvalid)
	assertRevoked(t, e.session(t, first.AccessToken), model.RevokeReplaced)

	if err := e.svc.CheckSession(ctx, e.principal(t, second.AccessToken).SessionID); err != nil {
		t.Fatalf("sesi baru harus aktif: %v", err)
	}
}

// Login di HP kedua tetap berhasil (sesinya sah), tapi HP itu belum menjadi device aktif:
// satu perangkat aktif per akun (§12.4).
func TestLogin_OtherDeviceKeepsBothSessions(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)

	for name, token := range map[string]string{"HP A": a.AccessToken, "HP B": b.AccessToken} {
		if err := e.svc.CheckSession(ctx, e.principal(t, token).SessionID); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !a.DeviceActive || b.DeviceActive {
		t.Fatalf("mau HP A aktif dan HP B belum aktif, dapat A=%v B=%v", a.DeviceActive, b.DeviceActive)
	}
	if !e.repo.devices[phoneA].IsActive || e.repo.devices[phoneB].IsActive {
		t.Fatal("hanya HP A yang boleh aktif sebelum pengguna memindahkan pengingat")
	}
}

// HP kedua tidak bisa lagi mengambil alih lewat /devices/activate: pindah wajib disetujui HP lama
// (DeviceTransferService). App versi lama memanggil activate otomatis tiap dibuka.
func TestActivateDevice_RefusesWhenAnotherDeviceActive(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)

	assertErr(t, e.svc.ActivateDevice(ctx, e.principal(t, b.AccessToken)), ErrTransferRequired)
	if !e.repo.devices[phoneA].IsActive || e.repo.devices[phoneB].IsActive {
		t.Fatal("HP A harus tetap aktif")
	}
	if err := e.svc.CheckSession(ctx, e.principal(t, a.AccessToken).SessionID); err != nil {
		t.Fatalf("sesi HP A tidak boleh dicabut: %v", err)
	}
}

// Tanpa HP aktif lain (mis. HP lama logout), activate tetap boleh.
func TestActivateDevice_WhenNoOtherActive(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)
	if err := e.svc.Logout(ctx, e.principal(t, a.AccessToken)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ActivateDevice(ctx, e.principal(t, b.AccessToken)); err != nil {
		t.Fatalf("ActivateDevice: %v", err)
	}
	if !e.repo.devices[phoneB].IsActive {
		t.Fatal("HP B harus aktif")
	}
}

func TestRefresh_RotatesTokens(t *testing.T) {
	e := newTestAuth(t)
	old := e.register(t, phoneA)

	e.clock.Advance(14 * time.Minute)
	pair, err := e.refresh(old.RefreshToken, phoneA)
	if err != nil {
		t.Fatal(err)
	}
	if pair.AccessToken == old.AccessToken || pair.RefreshToken == old.RefreshToken {
		t.Fatal("refresh harus menerbitkan dua token baru")
	}
	if e.principal(t, pair.AccessToken).SessionID != e.principal(t, old.AccessToken).SessionID {
		t.Error("rotasi harus tetap di sesi yang sama")
	}
	if got := e.session(t, pair.AccessToken).LastUsedAt; !got.Equal(e.clock.Now()) {
		t.Errorf("last_used_at = %v, mau %v", got, e.clock.Now())
	}

	for _, rt := range e.repo.refresh {
		if rt.TokenHash == hashToken(old.RefreshToken) && rt.UsedAt == nil {
			t.Error("refresh token lama harus ditandai used_at")
		}
	}
}

func TestRefresh_ReuseRevokesWholeSession(t *testing.T) {
	e := newTestAuth(t)
	stolen := e.register(t, phoneA).RefreshToken

	// Pemilik asli refresh duluan, lalu maling memakai token yang sama (di luar grace window).
	legit, err := e.refresh(stolen, phoneA)
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	_, err = e.refresh(stolen, phoneA)
	assertErr(t, err, ErrTokenReused)

	// Seluruh sesi mati, termasuk refresh token terbaru milik pemilik asli.
	_, err = e.refresh(legit.RefreshToken, phoneA)
	assertErr(t, err, authn.ErrTokenInvalid)
	assertErr(t, e.svc.CheckSession(ctx, e.principal(t, legit.AccessToken).SessionID), authn.ErrTokenInvalid)
	assertRevoked(t, e.session(t, legit.AccessToken), model.RevokeRefreshReuse)
}

func TestRefresh_FromOtherDeviceRevokes(t *testing.T) {
	e := newTestAuth(t)
	resp := e.register(t, phoneA)

	_, err := e.refresh(resp.RefreshToken, phoneB)
	assertErr(t, err, authn.ErrTokenInvalid)
	assertRevoked(t, e.session(t, resp.AccessToken), model.RevokeDeviceMismatch)
}

func TestRefresh_SlidingIdleExpiry(t *testing.T) {
	e := newTestAuth(t)
	refresh := e.register(t, phoneA).RefreshToken

	// Dipakai tiap 29 hari: sesi terus hidup karena masa berlaku bergeser tiap rotasi.
	for i := range 3 {
		e.clock.Advance(29 * 24 * time.Hour)
		pair, err := e.refresh(refresh, phoneA)
		if err != nil {
			t.Fatalf("rotasi ke-%d: %v", i+1, err)
		}
		refresh = pair.RefreshToken
	}

	// Tidak dipakai 30 hari: refresh ditolak, tapi sesinya tidak dianggap dicuri.
	e.clock.Advance(30 * 24 * time.Hour)
	_, err := e.refresh(refresh, phoneA)
	assertErr(t, err, authn.ErrTokenInvalid)
	for _, s := range e.repo.sessions {
		if s.RevokedAt != nil {
			t.Errorf("sesi kedaluwarsa tidak perlu dicabut, revoke_reason = %v", *s.RevokeReason)
		}
	}
}

func TestLogout(t *testing.T) {
	e := newTestAuth(t)
	resp := e.register(t, phoneA)
	e.repo.devices[phoneA].FCMToken = strPtr("tok")

	p := e.principal(t, resp.AccessToken)
	if err := e.svc.Logout(ctx, p); err != nil {
		t.Fatal(err)
	}

	assertErr(t, e.svc.CheckSession(ctx, p.SessionID), authn.ErrTokenInvalid)
	_, err := e.refresh(resp.RefreshToken, phoneA)
	assertErr(t, err, authn.ErrTokenInvalid)
	if d := e.repo.devices[phoneA]; d.FCMToken != nil || d.IsActive {
		t.Errorf("HP yang logout tidak boleh menerima push: fcm_token=%v is_active=%v", d.FCMToken, d.IsActive)
	}

	// Trade-off JWT: tanda tangannya tetap sah sampai exp walaupun sesi sudah dicabut.
	// Itu sebabnya route sensitif memakai CheckSession (middleware.RequireActiveSession).
	if _, err := e.verifier.Verify(ctx, resp.AccessToken); err != nil {
		t.Errorf("JWT diharapkan tetap lolos verifikasi tanda tangan sampai exp, err = %v", err)
	}
}

func TestLogoutAll(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)

	if err := e.svc.LogoutAll(ctx, e.principal(t, a.AccessToken)); err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{"HP A": a.AccessToken, "HP B": b.AccessToken} {
		if err := e.svc.CheckSession(ctx, e.principal(t, token).SessionID); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Errorf("%s: err = %v, mau ErrTokenInvalid", name, err)
		}
	}
}

func TestMe(t *testing.T) {
	e := newTestAuth(t)
	resp := e.register(t, phoneA)

	user, err := e.svc.Me(ctx, e.principal(t, resp.AccessToken))
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != testEmail {
		t.Errorf("email = %q, mau %q", user.Email, testEmail)
	}
}

func TestCheckSession_UnknownSession(t *testing.T) {
	assertErr(t, newTestAuth(t).svc.CheckSession(ctx, "0192b3c4-0000-7000-8000-00000000ffff"), authn.ErrTokenInvalid)
}
