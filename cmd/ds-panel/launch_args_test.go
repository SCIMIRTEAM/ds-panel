package main

import (
	"path/filepath"
	"strings"
	"testing"

	"ds-panel/internal/install"
)

func TestBuildServeLaunchArgsAbsoluteAndNonSensitive(t *testing.T) {
	t.Setenv("DS_DB_PASSWORD", "super-secret-password-value")
	store := install.Store{Data: "rel-data", KeyFile: "rel-keys/root.key"}
	args := buildServeLaunchArgs(store, listenAddr{
		Listen: "127.0.0.1:18990", HTTPListen: "127.0.0.1:18080", HTTPSListen: "127.0.0.1:18443",
	}, tlsLaunchOpts{
		Mode: "auto", Origin: "https://panel.example.invalid", Proxy: "127.0.0.1/32",
		Email: "ops@example.invalid", Staging: true, Directory: "https://acme.example.invalid/dir", PublicIP: "203.0.113.10",
	})

	joined := strings.Join(args, "\x00")
	if strings.Contains(joined, "super-secret-password-value") {
		t.Fatal("launch args leaked database password")
	}
	wantSub := func(want ...string) {
		t.Helper()
		found := false
		for i := 0; i+len(want) <= len(args); i++ {
			match := true
			for j := range want {
				if args[i+j] != want[j] {
					match = false
					break
				}
			}
			if match {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing %v in %v", want, args)
		}
	}
	absData, _ := filepath.Abs("rel-data")
	absKey, _ := filepath.Abs("rel-keys/root.key")
	wantSub("serve")
	wantSub("--data", absData)
	wantSub("--key-file", absKey)
	wantSub("--listen", "127.0.0.1:18990")
	wantSub("--origin", "https://panel.example.invalid")
	wantSub("--tls-mode", "auto")
	wantSub("--http-listen", "127.0.0.1:18080")
	wantSub("--https-listen", "127.0.0.1:18443")
	wantSub("--acme-staging")
}
