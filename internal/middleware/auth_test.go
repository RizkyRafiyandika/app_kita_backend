package middleware

import (
	"app-kita/internal/authn"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

type stubVerifier struct {
	err      error
	gotToken string
}

func (s *stubVerifier) Verify(_ context.Context, token string) (authn.Principal, error) {
	s.gotToken = token
	if s.err != nil {
		return authn.Principal{}, s.err
	}
	return authn.Principal{UserID: "u1", SessionID: "s1", DeviceID: "d1"}, nil
}

type stubChecker struct {
	err       error
	gotSessID string
}

func (s *stubChecker) CheckSession(_ context.Context, sessionID string) error {
	s.gotSessID = sessionID
	return s.err
}

type result struct {
	status  int
	code    string
	body    string
	wwwAuth string
}

func call(t *testing.T, app *fiber.App, authHeader string) result {
	t.Helper()
	req := httptest.NewRequest(fiber.MethodGet, "/", nil)
	if authHeader != "" {
		req.Header.Set(fiber.HeaderAuthorization, authHeader)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	var parsed struct{ Code string }
	_ = json.Unmarshal(body, &parsed)
	return result{resp.StatusCode, parsed.Code, string(body), resp.Header.Get(fiber.HeaderWWWAuthenticate)}
}

func TestRequireAuth(t *testing.T) {
	cases := []struct {
		name       string
		header     string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"tanpa header", "", nil, 401, "token_missing"},
		{"skema bukan Bearer", "Basic dXNlcjpwYXNz", nil, 401, "token_missing"},
		{"bearer kosong", "Bearer   ", nil, 401, "token_missing"},
		{"kedaluwarsa", "Bearer abc", authn.ErrTokenExpired, 401, "token_expired"},
		{"tidak berlaku", "Bearer abc", authn.ErrTokenInvalid, 401, "token_invalid"},
		{"error tak terduga", "Bearer abc", errors.New("boom"), 500, "internal_error"},
		{"sah, skema huruf kecil", "bearer abc", nil, 200, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := &stubVerifier{err: tc.err}
			app := fiber.New()
			app.Get("/", RequireAuth(v), func(c fiber.Ctx) error {
				return c.SendString(CurrentUser(c).UserID)
			})

			r := call(t, app, tc.header)
			if r.status != tc.wantStatus {
				t.Fatalf("status = %d, mau %d (%s)", r.status, tc.wantStatus, r.body)
			}
			if tc.wantStatus == fiber.StatusOK {
				if r.body != "u1" || v.gotToken != "abc" {
					t.Errorf("body=%q token=%q", r.body, v.gotToken)
				}
				return
			}
			if r.code != tc.wantCode {
				t.Errorf("code = %q, mau %q", r.code, tc.wantCode)
			}
			if tc.wantStatus == fiber.StatusUnauthorized && r.wwwAuth != "Bearer" {
				t.Error("401 wajib menyertakan WWW-Authenticate: Bearer")
			}
		})
	}
}

func TestRequireActiveSession(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"sesi aktif", nil, 200, ""},
		{"sesi sudah dicabut", authn.ErrTokenInvalid, 401, "token_invalid"},
		{"dipindahkan ke HP lain", authn.ErrSessionMoved, 401, "session_moved"},
		{"password diganti", authn.ErrSessionPasswordChanged, 401, "session_password_changed"},
		{"dicabut karena reuse", authn.ErrTokenReused, 401, "token_reused"},
		{"DB error", errors.New("db mati"), 500, "internal_error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checker := &stubChecker{err: tc.err}
			app := fiber.New()
			app.Get("/", RequireAuth(&stubVerifier{}), RequireActiveSession(checker), func(c fiber.Ctx) error {
				return c.SendString("ok")
			})

			r := call(t, app, "Bearer abc")
			if r.status != tc.wantStatus || r.code != tc.wantCode {
				t.Fatalf("status=%d code=%q, mau %d %q (%s)", r.status, r.code, tc.wantStatus, tc.wantCode, r.body)
			}
			if checker.gotSessID != "s1" {
				t.Errorf("session id yang dicek = %q, mau s1 (dari token)", checker.gotSessID)
			}
		})
	}
}

func TestRequireActiveSession_WithoutRequireAuth(t *testing.T) {
	checker := &stubChecker{}
	app := fiber.New()
	app.Get("/", RequireActiveSession(checker), func(c fiber.Ctx) error { return c.SendString("ok") })

	if r := call(t, app, "Bearer abc"); r.status != 401 {
		t.Fatalf("status = %d, route salah susun harus ditolak", r.status)
	}
	if checker.gotSessID != "" {
		t.Error("tidak boleh query DB dengan session id kosong")
	}
}

func TestRequireAuth_DeviceHeaderMustMatchToken(t *testing.T) {
	// stubVerifier selalu mengembalikan token milik device "d1"; header diisi UUID lain.
	cases := []struct {
		name       string
		device     string
		wantStatus int
	}{
		{"tanpa RequireDeviceID: tidak dicek", "", 200},
		{"header device lain", "0192b3c4-bbbb-7000-8000-00000000000b", 401},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			handlers := []any{RequireAuth(&stubVerifier{}), func(c fiber.Ctx) error { return c.SendString("ok") }}
			if tc.device != "" {
				handlers = append([]any{RequireDeviceID()}, handlers...)
			}
			app.Get("/", handlers[0], handlers[1:]...)

			req := httptest.NewRequest(fiber.MethodGet, "/", nil)
			req.Header.Set(fiber.HeaderAuthorization, "Bearer abc")
			if tc.device != "" {
				req.Header.Set(HeaderXDeviceID, tc.device)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("status = %d, mau %d", resp.StatusCode, tc.wantStatus)
			}
		})
	}
}
