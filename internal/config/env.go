package config

import (
	"fmt"
	"os"
	"path/filepath"
)

func getEnv(key, defaultValue string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultValue
}

// findInModule mencari file relatif dari working directory ke atas sampai root modul (folder
// yang berisi go.mod), supaya `go run` dari cmd/api maupun dari root repo sama-sama menemukan
// file seperti serviceAccountKey.json dan jwt_private.pem.
func findInModule(path string) (string, error) {
	if filepath.IsAbs(path) {
		_, err := os.Stat(path)
		return path, err
	}

	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}

	for dir := cwd; ; {
		candidate := filepath.Join(dir, path)
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}

		_, modErr := os.Stat(filepath.Join(dir, "go.mod"))
		parent := filepath.Dir(dir)
		if modErr == nil || parent == dir {
			return "", fmt.Errorf("%s (dicari dari %s sampai root modul)", path, cwd)
		}
		dir = parent
	}
}

// DebugEndpointsEnabled: endpoint uji coba (kirim FCM ke token mentah) hanya terpasang kalau
// ENABLE_DEBUG_ENDPOINTS=true. Default mati, supaya lupa konfigurasi tidak membukanya di server.
func DebugEndpointsEnabled() bool {
	return os.Getenv("ENABLE_DEBUG_ENDPOINTS") == "true"
}

// ProxyHeader menentukan header IP klien yang dipercaya saat request masuk lewat reverse proxy
// lokal/tunnel (loopback: ngrok, cloudflared, nginx). Default X-Forwarded-For.
func ProxyHeader() string {
	return getEnv("PROXY_HEADER", "X-Forwarded-For")
}
