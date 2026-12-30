// Package buildinfo holds build-time version metadata injected via -ldflags -X.
package buildinfo

import (
	"fmt"
	"runtime"
	"strings"
)

// These values may be overridden at build time via:
//
//	-ldflags "-X ds-panel/internal/buildinfo.Version=v0.1.0 ..."
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
	// ReleasePublicKey is the official Ed25519 key for release checksums.
	ReleasePublicKey = "RG9H+UCyJD2IPcw2pQbwG6mOY0UJFxdPJt9gwNbVSC4="
)

type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"buildTime"`
	GoVersion string `json:"goVersion"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

func Current() Info {
	v := strings.TrimSpace(Version)
	if v == "" {
		v = "dev"
	}
	c := strings.TrimSpace(Commit)
	if c == "" {
		c = "unknown"
	}
	bt := strings.TrimSpace(BuildTime)
	if bt == "" {
		bt = "unknown"
	}
	return Info{
		Version:   v,
		Commit:    c,
		BuildTime: bt,
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

func (i Info) String() string {
	return fmt.Sprintf("ds-panel %s (commit: %s, built: %s, go: %s, platform: %s/%s)",
		i.Version, i.Commit, i.BuildTime, i.GoVersion, i.OS, i.Arch)
}
