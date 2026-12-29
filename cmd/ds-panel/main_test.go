package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalIssueCommands(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "private")
	key := filepath.Join(root, "keys", "root.key")
	invoke := func(name string, success bool) string {
		t.Helper()
		var stdout bytes.Buffer
		err := run(t.Context(), []string{name, "--data", data, "--key-file", key}, &stdout)
		if (err == nil) != success {
			t.Fatalf("%s returned unexpected status", name)
		}
		if !success {
			if stdout.Len() != 0 {
				t.Fatal("emitted output on failure")
			}
			return ""
		}
		code, ok := strings.CutSuffix(stdout.String(), "\n")
		raw, err := base64.RawURLEncoding.DecodeString(code)
		if !ok || err != nil || len(raw) != 32 || strings.ContainsAny(code, "\r\n") {
			t.Fatal("expected one random code on stdout")
		}
		return code
	}
	invoke("reissue-code", false)
	invoke("recover", false)
	previous := invoke("init", true)
	invoke("init", false)
	if next := invoke("reissue-code", true); previous == next {
		t.Fatal("code was not rotated")
	}
	for _, path := range []string{"install.lock", "state/install.lock"} {
		if _, err := os.Stat(filepath.Join(data, path)); !os.IsNotExist(err) {
			t.Fatal("created an installation marker")
		}
	}
}
