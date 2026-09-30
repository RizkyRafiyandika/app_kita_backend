package middleware

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestRequireDeviceID(t *testing.T) {
	cases := []struct {
		name       string
		header     string
		wantStatus int
		wantDevice string
	}{
		{"tanpa header", "", 400, ""},
		{"bukan UUID", "hp-budi", 400, ""},
		{"UUID huruf besar dinormalisasi", " 0192B3C4-AAAA-7000-8000-00000000000A ", 200, "0192b3c4-aaaa-7000-8000-00000000000a"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", RequireDeviceID(), func(c fiber.Ctx) error {
				return c.SendString(DeviceID(c))
			})

			req := httptest.NewRequest(fiber.MethodGet, "/", nil)
			if tc.header != "" {
				req.Header.Set(HeaderXDeviceID, tc.header)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)

			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, mau %d (%s)", resp.StatusCode, tc.wantStatus, body)
			}
			if tc.wantStatus == 200 && string(body) != tc.wantDevice {
				t.Errorf("DeviceID(c) = %q, mau %q", body, tc.wantDevice)
			}
		})
	}
}

func TestDeviceID_EmptyWithoutMiddleware(t *testing.T) {
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error { return c.SendString("[" + DeviceID(c) + "]") })

	resp, err := app.Test(httptest.NewRequest(fiber.MethodGet, "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, _ := io.ReadAll(resp.Body); string(body) != "[]" {
		t.Errorf("body = %s, mau kosong", body)
	}
}
