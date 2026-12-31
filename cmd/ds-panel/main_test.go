package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ds-panel/internal/catalog"
)

func TestAutoTLSListenersHealthAndBindError(t *testing.T) {
	// Helpful permission error message mentions 80/443 privileges & custom ports
	err := bindError("HTTPS", ":443", syscall.EACCES)
	msg := err.Error()
	for _, want := range []string{"80/443", "CAP_NET_BIND_SERVICE", "Administrator", "--http-listen"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("bindError missing %q: %s", want, msg)
		}
	}

	// Pick two free ephemeral loopback ports for auto-TLS dual-listener test.
	getFreeAddr := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		return addr
	}
	httpAddr := getFreeAddr()
	httpsAddr := getFreeAddr()

	root := t.TempDir()
	data := filepath.Join(root, "data")
	key := filepath.Join(root, "keys", "root.key")

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		var out bytes.Buffer
		done <- run(ctx, []string{
			"serve",
			"--data", data,
			"--key-file", key,
			"--tls-mode", "auto",
			"--http-listen", httpAddr,
			"--https-listen", httpsAddr,
		}, &out)
	}()

	// Wait briefly until health subcommand passes against auto-TLS HTTP listener.
	var healthErr error
	for range 30 {
		var out bytes.Buffer
		healthErr = run(t.Context(), []string{
			"health",
			"--tls-mode", "auto",
			"--http-listen", httpAddr,
		}, &out)
		if healthErr == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if healthErr != nil {
		cancel()
		t.Fatalf("health check in auto-TLS mode failed: %v", healthErr)
	}

	// Verify HTTPS listener is actually accepting TCP connections.
	conn, err := net.DialTimeout("tcp", httpsAddr, time.Second)
	if err != nil {
		cancel()
		t.Fatalf("HTTPS listener not reachable on %s: %v", httpsAddr, err)
	}
	conn.Close()

	cancel()
	select {
	case srvErr := <-done:
		if srvErr != nil {
			t.Fatalf("auto-TLS server exited with error: %v", srvErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("auto-TLS server did not shut down cleanly")
	}
}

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

func TestHTTPWriteTimeoutExceedsCatalogPullBudget(t *testing.T) {
	srv := newHTTPServer(nil, nil)
	if srv.WriteTimeout <= catalog.MofangFetchBudget {
		t.Fatalf("WriteTimeout %s must exceed catalog pull budget %s", srv.WriteTimeout, catalog.MofangFetchBudget)
	}
	if srv.WriteTimeout < 3*time.Minute {
		t.Fatalf("WriteTimeout %s too short for pull plus result persistence", srv.WriteTimeout)
	}
}
