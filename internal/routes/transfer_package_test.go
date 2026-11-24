package routes_test

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type apiResp struct {
	Status int
	Code   string
	Data   map[string]any
}

func callJSON(t *testing.T, app *fiber.App, method, path, device, token string, body any) apiResp {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Device-ID", device)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Code string         `json:"code"`
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(raw, &parsed)
	return apiResp{Status: resp.StatusCode, Code: parsed.Code, Data: parsed.Data}
}

func transferOf(t *testing.T, r apiResp) map[string]any {
	t.Helper()
	tr, ok := r.Data["transfer"].(map[string]any)
	if !ok {
		t.Fatalf("respons tanpa data.transfer: %+v", r)
	}
	return tr
}

// Data obat ikut pindah HP lewat HTTP: body kosong tetap jalan (app versi lama), kunci publik
// HP baru terlihat oleh HP lama, paket kebesaran 413, paket hanya untuk HP tujuan sampai di-ack.
func TestRoutes_TransferPackageFlow(t *testing.T) {
	app := newApp(t)
	phoneA, phoneB := uuid.NewString(), uuid.NewString()
	email := "pindah-" + uuid.NewString()[:8] + "@example.com"

	reg := callJSON(t, app, "POST", "/api/v1/auth/register", phoneA, "", map[string]string{
		"email": email, "password": "Rahasia123!", "display_name": "Ibu", "app_version": "1.0.0",
	})
	if reg.Status != 201 && reg.Status != 200 {
		t.Fatalf("register: %+v", reg)
	}
	tokA, _ := reg.Data["access_token"].(string)
	login := callJSON(t, app, "POST", "/api/v1/auth/login", phoneB, "", map[string]string{
		"identifier": email, "password": "Rahasia123!", "app_version": "1.0.0",
	})
	tokB, _ := login.Data["access_token"].(string)
	if tokA == "" || tokB == "" {
		t.Fatalf("token kosong: reg=%+v login=%+v", reg, login)
	}

	// App versi lama: POST tanpa body.
	r := callJSON(t, app, "POST", "/api/v1/devices/transfer", phoneB, tokB, nil)
	if r.Status != 201 {
		t.Fatalf("request tanpa body: %+v", r)
	}
	id, _ := transferOf(t, r)["id"].(string)
	if pk := transferOf(t, r)["public_key"]; pk != nil {
		t.Fatalf("tanpa body public_key harus null, dapat %v", pk)
	}

	if r := callJSON(t, app, "POST", "/api/v1/devices/transfer", phoneB, tokB, map[string]string{"public_key": "pendek"}); r.Status != 400 || r.Code != "validation_error" {
		t.Fatalf("kunci tidak sah: mau 400 validation_error, dapat %+v", r)
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 91))
	r = callJSON(t, app, "POST", "/api/v1/devices/transfer", phoneB, tokB, map[string]string{"public_key": key})
	if r.Status != 200 || transferOf(t, r)["id"] != id || transferOf(t, r)["public_key"] != key {
		t.Fatalf("ulang dengan kunci: %+v", r)
	}

	in := callJSON(t, app, "GET", "/api/v1/devices/transfer/incoming", phoneA, tokA, nil)
	if in.Status != 200 || transferOf(t, in)["public_key"] != key || transferOf(t, in)["has_package"] != false {
		t.Fatalf("incoming HP lama: %+v", in)
	}

	// Belum selesai: belum ada paket.
	if r := callJSON(t, app, "GET", "/api/v1/devices/transfer/"+id+"/package", phoneB, tokB, nil); r.Status != 404 || r.Code != "package_not_found" {
		t.Fatalf("paket sebelum selesai: %+v", r)
	}

	big := make([]byte, 2<<20+1)
	_, _ = rand.Read(big)
	if r := callJSON(t, app, "POST", "/api/v1/devices/transfer/"+id+"/approve", phoneA, tokA,
		map[string]string{"package": base64.StdEncoding.EncodeToString(big)}); r.Status != 413 || r.Code != "package_too_large" {
		t.Fatalf("paket kebesaran: mau 413 package_too_large, dapat %+v", r)
	}

	if r := callJSON(t, app, "POST", "/api/v1/devices/transfer/"+id+"/approve", phoneA, tokA,
		map[string]string{"package": base64.StdEncoding.EncodeToString([]byte("bukan paket"))}); r.Status != 400 || r.Code != "validation_error" {
		t.Fatalf("paket cacat: mau 400 validation_error, dapat %+v", r)
	}

	payload := binary.BigEndian.AppendUint16([]byte("AKT2"), 91)
	payload = append(payload, make([]byte, 91+12+40)...)
	r = callJSON(t, app, "POST", "/api/v1/devices/transfer/"+id+"/approve", phoneA, tokA,
		map[string]string{"package": base64.StdEncoding.EncodeToString(payload)})
	if r.Status != 200 || transferOf(t, r)["status"] != "completed" || transferOf(t, r)["has_package"] != true {
		t.Fatalf("approve dengan paket: %+v", r)
	}

	got := callJSON(t, app, "GET", "/api/v1/devices/transfer/"+id+"/package", phoneB, tokB, nil)
	if got.Status != 200 || got.Data["package"] != base64.StdEncoding.EncodeToString(payload) {
		t.Fatalf("ambil paket: %+v", got)
	}
	for i := 0; i < 2; i++ {
		if r := callJSON(t, app, "DELETE", "/api/v1/devices/transfer/"+id+"/package", phoneB, tokB, nil); r.Status != 200 {
			t.Fatalf("ack #%d: %+v", i, r)
		}
	}
	if r := callJSON(t, app, "GET", "/api/v1/devices/transfer/"+id+"/package", phoneB, tokB, nil); r.Status != 404 || r.Code != "package_not_found" {
		t.Fatalf("setelah ack: %+v", r)
	}
}
