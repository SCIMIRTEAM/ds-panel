//go:build !windows

package upgrade

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRestartFallbackFakeServer(t *testing.T) {
	if os.Getenv("DS_RESTART_FALLBACK_FAKE") != "1" {
		return
	}
	sep := -1
	for i, a := range os.Args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(os.Args) {
		os.Exit(2)
	}
	args := os.Args[sep+1:]
	if args[0] != "serve" {
		os.Exit(2)
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	dataDir := fs.String("data", os.Getenv("DS_DATA_DIR"), "")
	keyFile := fs.String("key-file", os.Getenv("DS_KEY_FILE"), "")
	listen := fs.String("listen", os.Getenv("DS_LISTEN"), "127.0.0.1:8080")
	fs.String("tls-mode", "off", "")
	if err := fs.Parse(args[1:]); err != nil {
		os.Exit(2)
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		os.Exit(3)
	}
	readyzURL := "http://127.0.0.1:" + fmt.Sprint(ln.Addr().(*net.TCPAddr).Port) + "/readyz"
	healthy := *dataDir == os.Getenv("DS_FAKE_EXPECT_DATA") && *keyFile == os.Getenv("DS_FAKE_EXPECT_KEY")
	_ = WriteServerMeta(*dataDir, ServerMeta{
		PID:        os.Getpid(),
		BootID:     randomID(),
		BinaryPath: os.Args[0],
		Args:       []string{"serve"},
		ReadyzURL:  readyzURL,
		DeployMode: DeployModeStandalone,
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if healthy {
			cwd, _ := os.Getwd()
			_ = json.NewEncoder(w).Encode(map[string]any{"ready": true, "cwd": cwd})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ready":false,"reason":"database_unavailable"}`))
	})
	srv := &http.Server{Handler: mux}
	_ = srv.Serve(ln)
	select {}
}

func TestRestartServiceFallbackUsesRecordedLaunchArgs(t *testing.T) {
	freeAddr := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		return addr
	}

	runCase := func(t *testing.T, storeLaunchInMeta bool) {
		root := t.TempDir()
		dataDir := filepath.Join(root, "data")
		keyFile := filepath.Join(root, "keys", "root.key")
		workDir := filepath.Join(root, "workdir")
		for _, d := range []string{dataDir, filepath.Dir(keyFile), workDir} {
			if err := os.MkdirAll(d, 0700); err != nil {
				t.Fatal(err)
			}
		}
		wantListen := freeAddr()
		wrongListen := freeAddr()
		readyzURL := "http://127.0.0.1:" + strings.Split(wantListen, ":")[1] + "/readyz"

		launchArgs := []string{
			"serve", "--data", dataDir, "--key-file", keyFile,
			"--listen", wantListen, "--tls-mode", "off",
		}

		// Simulate helper/CLI environment carrying wrong defaults instead of service env.
		t.Setenv("DS_RESTART_FALLBACK_FAKE", "1")
		t.Setenv("DS_DATA_DIR", filepath.Join(root, "wrong-data"))
		t.Setenv("DS_KEY_FILE", filepath.Join(root, "wrong-keys", "root.key"))
		t.Setenv("DS_LISTEN", wrongListen)
		t.Setenv("DS_FAKE_EXPECT_DATA", dataDir)
		t.Setenv("DS_FAKE_EXPECT_KEY", keyFile)

		if storeLaunchInMeta {
			_ = WriteServerMeta(dataDir, ServerMeta{
				PID:        99999999,
				BootID:     "old-boot",
				BinaryPath: "unused",
				Args:       []string{"serve"},
				LaunchArgs: launchArgs,
				WorkDir:    workDir,
				ReadyzURL:  readyzURL,
				DeployMode: DeployModeStandalone,
			})
		}

		script := filepath.Join(root, "fake-ds-panel")
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		scriptBody := "#!/bin/sh\nexec \"" + self + "\" -test.run=^TestRestartFallbackFakeServer$ -- \"$@\" >>\"" + filepath.Join(root, "fake-server.log") + "\" 2>&1\n"
		if err := os.WriteFile(script, []byte(scriptBody), 0755); err != nil {
			t.Fatal(err)
		}

		cfg := Config{
			DataDir:            dataDir,
			KeyFile:            keyFile,
			BinaryPath:         script,
			ServerPID:          99999999,
			ServerArgs:         []string{"serve"},
			ReadyzURL:          readyzURL,
			DeployModeOverride: DeployModeStandalone,
			HealthTimeout:      8 * time.Second,
			HealthPollInterval: 50 * time.Millisecond,
		}
		if !storeLaunchInMeta {
			cfg.ServerLaunchArgs = launchArgs
			cfg.ServerWorkDir = workDir
		}
		m := NewManager(cfg)

		ctx := context.Background()
		if err := m.restartService(ctx, script, true); err != nil {
			t.Fatalf("restartService failed: %v", err)
		}
		hs, err := m.waitForHealth(ctx, "old-boot")
		if err != nil || !hs.Ready {
			logB, _ := os.ReadFile(filepath.Join(root, "fake-server.log"))
			t.Fatalf("expected ready after fallback restart, got hs=%+v err=%v log=%s", hs, err, logB)
		}

		meta, ok := ReadServerMeta(dataDir)
		if !ok {
			t.Fatal("server.json not written by relaunched server")
		}
		t.Cleanup(func() {
			_ = syscall.Kill(meta.PID, syscall.SIGKILL)
			for i := 0; i < 20 && processAlive(meta.PID); i++ {
				time.Sleep(50 * time.Millisecond)
			}
		})
		if meta.PID == 99999999 || meta.ReadyzURL != readyzURL {
			t.Fatalf("unexpected relaunched meta: %+v", meta)
		}
		if meta.BootID == "old-boot" {
			t.Fatal("boot ID did not change")
		}
		res, err := http.Get(meta.ReadyzURL)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body struct {
			Ready bool   `json:"ready"`
			CWD   string `json:"cwd"`
		}
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil || !body.Ready {
			t.Fatalf("unexpected readyz body: %+v err=%v", body, err)
		}
		if wantCWD := workDir; body.CWD != wantCWD {
			t.Fatalf("relaunched cwd = %q, want %q", body.CWD, wantCWD)
		}
	}

	t.Run("launch args from server.json", func(t *testing.T) { runCase(t, true) })
	t.Run("launch args from manager/job spec config", func(t *testing.T) { runCase(t, false) })
}

func TestJobSpecCarriesServerLaunchArgs(t *testing.T) {
	spec := JobSpec{
		DataDir:          "/tmp/data",
		KeyFile:          "/tmp/key",
		ServerLaunchArgs: []string{"serve", "--data", "/tmp/data"},
		ServerWorkDir:    "/tmp",
	}
	m := ManagerFromJobSpec(spec, "")
	if len(m.cfg.ServerLaunchArgs) != 3 || m.cfg.ServerWorkDir != "/tmp" {
		t.Fatalf("ManagerFromJobSpec dropped launch params: %+v", m.cfg)
	}
}
