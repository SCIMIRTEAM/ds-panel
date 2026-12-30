package buildinfo

import (
	"strings"
	"testing"
)

func TestOfficialReleasePublicKey(t *testing.T) {
	if ReleasePublicKey != "RG9H+UCyJD2IPcw2pQbwG6mOY0UJFxdPJt9gwNbVSC4=" {
		t.Fatal("default build must trust the official release public key")
	}
}

func TestBuildInfoDefaultsAndOverrides(t *testing.T) {
	origV, origC, origT := Version, Commit, BuildTime
	defer func() { Version, Commit, BuildTime = origV, origC, origT }()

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
