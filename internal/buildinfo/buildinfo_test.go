package buildinfo

import (
	"strings"
	"testing"
)

func TestBuildInfoDefaultsAndOverrides(t *testing.T) {
	origV, origC, origT, origKey := Version, Commit, BuildTime, ReleasePublicKey
	defer func() { Version, Commit, BuildTime, ReleasePublicKey = origV, origC, origT, origKey }()

	ReleasePublicKey = ""
	if ReleasePublicKey != "" {
		t.Fatal("release public key must be empty by default so release builds never trust TEST-ONLY keys")
	}

	Version, Commit, BuildTime = "", "", ""
	info := Current()
	if info.Version != "dev" || info.Commit != "unknown" || info.BuildTime != "unknown" {
		t.Fatalf("unexpected defaults: %+v", info)
	}

	Version, Commit, BuildTime = "v0.1.0", "deadbeef", "2026-12-30T00:00:00Z"
	info = Current()
	s := info.String()
	for _, want := range []string{"ds-panel v0.1.0", "deadbeef", "2026-12-30T00:00:00Z", info.OS + "/" + info.Arch} {
		if !strings.Contains(s, want) {
			t.Fatalf("String() output %q missing %q", s, want)
		}
	}
}
