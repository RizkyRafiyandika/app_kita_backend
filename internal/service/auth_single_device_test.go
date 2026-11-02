package service

import (
	"app-kita/internal/authn"
	"app-kita/internal/model"
	"testing"
	"time"
)

// Login dari HP kedua tidak mengambil alih: responsnya memberi tahu HP mana yang sedang aktif.
func TestLogin_ReportsActiveDevice(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	if a.ActiveDevice != nil {
		t.Fatalf("HP aktif sendiri: active_device harus null, dapat %+v", a.ActiveDevice)
	}
	name := "Samsung A14"
	e.repo.devices[phoneA].DeviceName = &name

	b := e.login(t, phoneB)
	if b.DeviceActive || b.ActiveDevice == nil || b.ActiveDevice.DeviceName == nil ||
		*b.ActiveDevice.DeviceName != name || b.ActiveDevice.LastSeenAt == nil {
		t.Fatalf("login HP B: device_active=%v active_device=%+v", b.DeviceActive, b.ActiveDevice)
	}
	if again := e.login(t, phoneA); !again.DeviceActive || again.ActiveDevice != nil {
		t.Fatalf("login ulang HP A: device_active=%v active_device=%+v", again.DeviceActive, again.ActiveDevice)
	}
}

func TestMe_DeviceStatus(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)

	meA, err := e.svc.Me(ctx, e.principal(t, a.AccessToken))
	if err != nil {
		t.Fatal(err)
	}
	if meA.Email != testEmail || !meA.DeviceActive || meA.ActiveDevice != nil {
		t.Fatalf("me HP A = %+v", meA)
	}
	meB, err := e.svc.Me(ctx, e.principal(t, b.AccessToken))
	if err != nil {
		t.Fatal(err)
	}
	if meB.DeviceActive || meB.ActiveDevice == nil || meB.ActiveDevice.LastSeenAt == nil {
		t.Fatalf("me HP B = %+v (active_device %+v)", meB, meB.ActiveDevice)
	}
}

// Respons rotasi hilang di jalan → app mengirim token yang sama lagi. Dalam 30 detik dari device
// yang sama, itu bukan pencurian: terbitkan pasangan baru, dan anak yang tak pernah sampai mati.
func TestRefresh_NetworkRetryWithinGrace(t *testing.T) {
	e := newTestAuth(t)
	orig := e.register(t, phoneA).RefreshToken

	lost, err := e.refresh(orig, phoneA) // jawaban ini "tidak sampai" ke app
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(10 * time.Second)
	retry, err := e.refresh(orig, phoneA)
	if err != nil {
		t.Fatalf("retry dalam grace window harus berhasil: %v", err)
	}
	if retry.RefreshToken == lost.RefreshToken {
		t.Fatal("retry harus menerbitkan refresh token baru")
	}
	next, err := e.refresh(retry.RefreshToken, phoneA)
	if err != nil {
		t.Fatalf("token hasil retry harus bisa dipakai: %v", err)
	}

	// Token yang "hilang" sudah mati; kalau muncul, itu reuse dan sesi dicabut.
	_, err = e.refresh(lost.RefreshToken, phoneA)
	assertErr(t, err, ErrTokenReused)
	assertRevoked(t, e.session(t, next.AccessToken), model.RevokeRefreshReuse)
	assertErr(t, e.svc.CheckSession(ctx, e.principal(t, next.AccessToken).SessionID), authn.ErrTokenReused)
}

func TestRefresh_RetryNotAllowed(t *testing.T) {
	cases := map[string]func(e *testEnv, orig string) (deviceID string){
		"lewat 30 detik": func(e *testEnv, orig string) string {
			e.clock.Advance(refreshGraceWindow + time.Second)
			return phoneA
		},
		"dari device lain": func(e *testEnv, orig string) string {
			e.clock.Advance(5 * time.Second)
			return phoneB
		},
		"anaknya sudah dipakai": func(e *testEnv, orig string) string {
			// Jawaban rotasi sampai dan sudah dipakai: token lama yang muncul lagi pasti salinan.
			return phoneA
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newTestAuth(t)
			resp := e.register(t, phoneA)
			child, err := e.refresh(resp.RefreshToken, phoneA)
			if err != nil {
				t.Fatal(err)
			}
			if name == "anaknya sudah dipakai" {
				if _, err := e.refresh(child.RefreshToken, phoneA); err != nil {
					t.Fatal(err)
				}
			}
			s := e.repo.sessions[e.principal(t, child.AccessToken).SessionID]
			_, err = e.refresh(resp.RefreshToken, setup(e, resp.RefreshToken))
			assertErr(t, err, ErrTokenReused)
			assertRevoked(t, s, model.RevokeRefreshReuse)
		})
	}
}

func TestChangePassword_RevokesOtherSessions(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)
	tok := "fcm-hp-b"
	e.repo.devices[phoneB].FCMToken = &tok
	pA, pB := e.principal(t, a.AccessToken), e.principal(t, b.AccessToken)

	newPassword := "rahasiaBaru99"
	if err := e.svc.ChangePassword(ctx, pA, &model.ChangePasswordRequest{CurrentPassword: testPassword, NewPassword: newPassword}); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}

	if err := e.svc.CheckSession(ctx, pA.SessionID); err != nil {
		t.Fatalf("sesi HP yang mengganti password harus tetap hidup: %v", err)
	}
	if _, err := e.refresh(a.RefreshToken, phoneA); err != nil {
		t.Fatalf("refresh HP A: %v", err)
	}
	assertRevoked(t, e.repo.sessions[pB.SessionID], model.RevokePasswordChanged)
	assertErr(t, e.svc.CheckSession(ctx, pB.SessionID), authn.ErrSessionPasswordChanged)
	_, err := e.refresh(b.RefreshToken, phoneB)
	assertErr(t, err, authn.ErrSessionPasswordChanged)
	if e.repo.devices[phoneB].FCMToken != nil {
		t.Error("HP yang dikeluarkan tidak boleh lagi menerima push")
	}

	_, err = e.svc.Login(ctx, phoneB, &model.LoginRequest{Email: testEmail, Password: testPassword})
	assertErr(t, err, ErrInvalidCredentials)
	if _, err := e.svc.Login(ctx, phoneB, &model.LoginRequest{Email: testEmail, Password: newPassword}); err != nil {
		t.Fatalf("login dengan password baru: %v", err)
	}
}

func TestChangePassword_Refused(t *testing.T) {
	e := newTestAuth(t)
	a := e.register(t, phoneA)
	b := e.login(t, phoneB)
	pA, pB := e.principal(t, a.AccessToken), e.principal(t, b.AccessToken)

	err := e.svc.ChangePassword(ctx, pA, &model.ChangePasswordRequest{CurrentPassword: "salah-salah", NewPassword: "rahasiaBaru99"})
	assertErr(t, err, ErrPasswordWrong)
	err = e.svc.ChangePassword(ctx, pA, &model.ChangePasswordRequest{CurrentPassword: testPassword, NewPassword: "pendek"})
	assertErr(t, err, ErrValidation)

	// HP yang belum aktif tidak bisa mengeluarkan HP aktif lewat ganti password (jalan belakang
	// untuk mengambil alih tanpa persetujuan); ia harus minta pindah dulu.
	err = e.svc.ChangePassword(ctx, pB, &model.ChangePasswordRequest{CurrentPassword: testPassword, NewPassword: "rahasiaBaru99"})
	assertErr(t, err, ErrTransferRequired)
	if err := e.svc.CheckSession(ctx, pA.SessionID); err != nil {
		t.Fatalf("sesi HP A tidak boleh tersentuh: %v", err)
	}
	if _, err := e.svc.Login(ctx, phoneC, &model.LoginRequest{Email: testEmail, Password: testPassword}); err != nil {
		t.Fatalf("password lama harus tetap berlaku: %v", err)
	}
}
