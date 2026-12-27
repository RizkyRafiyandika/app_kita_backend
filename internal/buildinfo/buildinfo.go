package buildinfo

import (
	"os"
	"strings"
)

// Nilai bawaan saat `go run` lokal; saat build Docker/CI disuntikkan lewat `-ldflags`.
var (
	Version = "dev"
	Commit  = "unknown"
	BuiltAt = "unknown"
)

// Info merangkum metadata build yang sedang berjalan untuk startup log, /admin/runtime,
// dan metrik Prometheus appkita_build_info.
type Info struct {
	Version     string `json:"version"`
	Commit      string `json:"commit"`
	ShortCommit string `json:"short_commit"`
	BuiltAt     string `json:"built_at"`
}

// Current mengembalikan metadata build aktif. Jika image di-build dari branch (`dev`/`main`)
// lalu dipin ke tag rilis lewat env `APP_VERSION` (mis. `v1.0.0`), env dipakai agar versi
// rilis tetap akurat tanpa perlu rebuild binary dua kali.
func Current() Info {
	ver := strings.TrimSpace(Version)
	if envVer := strings.TrimSpace(os.Getenv("APP_VERSION")); envVer != "" && (ver == "" || ver == "dev" || ver == "main" || ver == "master") {
		ver = envVer
	}
	if ver == "" {
		ver = "dev"
	}

	commit := strings.TrimSpace(Commit)
	if commit == "" {
		commit = "unknown"
	}

	builtAt := strings.TrimSpace(BuiltAt)
	if builtAt == "" {
		builtAt = "unknown"
	}

	return Info{
		Version:     ver,
		Commit:      commit,
		ShortCommit: shortenCommit(commit),
		BuiltAt:     builtAt,
	}
}

func shortenCommit(commit string) string {
	if commit == "" || commit == "unknown" {
		return "unknown"
	}
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
