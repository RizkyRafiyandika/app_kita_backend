package buildinfo

import "testing"

func TestCurrentDefaultsAndShortCommit(t *testing.T) {
	origVer, origCommit, origBuilt := Version, Commit, BuiltAt
	defer func() {
		Version, Commit, BuiltAt = origVer, origCommit, origBuilt
	}()

	t.Setenv("APP_VERSION", "")
	Version = "v1.2.3"
	Commit = "9be5675d102dce1f9e3ba0943133a109503836d1"
	BuiltAt = "2026-12-27T14:00:00Z"

	got := Current()
	if got.Version != "v1.2.3" {
		t.Fatalf("Version = %q, want v1.2.3", got.Version)
	}
	if got.ShortCommit != "9be5675" {
		t.Fatalf("ShortCommit = %q, want 9be5675", got.ShortCommit)
	}
	if got.BuiltAt != "2026-12-27T14:00:00Z" {
		t.Fatalf("BuiltAt = %q", got.BuiltAt)
	}
}

func TestAppVersionEnvOverridesMutableBranchVersionOnly(t *testing.T) {
	origVer, origCommit := Version, Commit
	defer func() {
		Version, Commit = origVer, origCommit
	}()

	Commit = "abc1234"
	t.Setenv("APP_VERSION", "v1.0.0")

	Version = "main"
	if got := Current().Version; got != "v1.0.0" {
		t.Fatalf("Version on main with APP_VERSION env = %q, want v1.0.0", got)
	}

	// Tag yang sudah tertanam lewat ldflags tidak boleh ditimpa oleh env.
	Version = "v2.0.0"
	if got := Current().Version; got != "v2.0.0" {
		t.Fatalf("Version on pinned ldflags = %q, want v2.0.0", got)
	}
}
