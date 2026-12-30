package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"ds-panel/internal/buildinfo"
)

func TestVersionCommandAndFlags(t *testing.T) {
	origV, origC, origT := buildinfo.Version, buildinfo.Commit, buildinfo.BuildTime
	buildinfo.Version, buildinfo.Commit, buildinfo.BuildTime = "v0.1.0-rc1", "abc123def", "2026-12-30T00:00:00Z"
	defer func() { buildinfo.Version, buildinfo.Commit, buildinfo.BuildTime = origV, origC, origT }()

	var out bytes.Buffer
	if err := run(t.Context(), []string{"version"}, &out); err != nil {
		t.Fatalf("version command failed: %v", err)
	}
	for _, want := range []string{"ds-panel v0.1.0-rc1", "abc123def", "2026-12-30T00:00:00Z"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("version output %q missing %q", out.String(), want)
		}
	}

	out.Reset()
	if err := run(t.Context(), []string{"version", "--json"}, &out); err != nil {
		t.Fatalf("version --json failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if parsed["version"] != "v0.1.0-rc1" || parsed["commit"] != "abc123def" || parsed["buildTime"] != "2026-12-30T00:00:00Z" {
		t.Fatalf("unexpected JSON build info: %+v", parsed)
	}
	if err := run(t.Context(), []string{"version", "extra"}, &out); err == nil {
		t.Fatal("version with unexpected positional arg must fail")
	}
}

func TestUpgradeAndRollbackCLIFlags(t *testing.T) {
	t.Setenv("DS_UPGRADE_ALLOW_LOCAL_TEST", "true")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"v0.3.0-rc1","name":"v0.3.0-rc1","prerelease":true,"published_at":"2026-12-29T00:00:00Z","body":"rc"},
			{"tag_name":"v0.2.0","name":"v0.2.0","prerelease":false,"published_at":"2026-12-28T00:00:00Z","body":"stable"}
		]`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	keyFile := filepath.Join(dir, "root.key")
	ctx := t.Context()

	var out bytes.Buffer
	err := run(ctx, []string{"upgrade", "--check", "--data", dataDir, "--key-file", keyFile, "--source", srv.URL + "/releases"}, &out)
	if err != nil {
		t.Fatalf("upgrade --check failed: %v", err)
	}
	if !strings.Contains(out.String(), "最新版本: v0.2.0") || !strings.Contains(out.String(), "当前版本:") {
		t.Fatalf("unexpected --check output: %s", out.String())
	}

	out.Reset()
	err = run(ctx, []string{"upgrade", "--check", "--channel", "prerelease", "--data", dataDir, "--key-file", keyFile, "--source", srv.URL + "/releases"}, &out)
	if err != nil || !strings.Contains(out.String(), "最新版本: v0.3.0-rc1") {
		t.Fatalf("prerelease channel check failed: %s err=%v", out.String(), err)
	}

	// Stable channel rejects prerelease target via --version.
	err = run(ctx, []string{"upgrade", "--version", "not-a-semver", "--yes", "--data", dataDir, "--key-file", keyFile}, &out)
	if err == nil {
		t.Fatal("invalid version must fail before confirmation")
	}

	// Non-interactive stdin without --yes must not proceed.
	err = run(ctx, []string{"upgrade", "--version", "v0.2.0", "--data", dataDir, "--key-file", keyFile}, &out)
	if err == nil {
		t.Fatal("upgrade without --yes on non-TTY stdin must not run")
	}

	// Rollback with no saved rollback info returns a clear error.
	err = run(ctx, []string{"rollback", "--yes", "--data", dataDir, "--key-file", keyFile}, &out)
	if err == nil || !strings.Contains(err.Error(), "回滚") {
		t.Fatalf("expected rollback missing target error, got %v", err)
	}

	// Internal helper flag requires job file.
	if err = run(ctx, []string{"upgrade", "--apply"}, &out); err == nil {
		t.Fatal("--apply without --job-file must fail")
	}
}
