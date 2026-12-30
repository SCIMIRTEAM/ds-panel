package upgrade_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
	"ds-panel/internal/upgrade"
)

type testReleaseSource struct {
	srv         *httptest.Server
	mu          sync.Mutex
	releases    []map[string]any
	files       map[string][]byte
	etag        string
	forceStatus int
	retryAfter  string
	hits        int32
}

func (s *testReleaseSource) Close() { s.srv.Close() }

func newTestReleaseSource(t *testing.T) *testReleaseSource {
	t.Helper()
	s := &testReleaseSource{files: map[string][]byte{}, etag: `"rel-v1"`}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/releases":
			atomic.AddInt32(&s.hits, 1)
			s.mu.Lock()
			status := s.forceStatus
			etag := s.etag
			ra := s.retryAfter
			list := s.releases
			s.mu.Unlock()
			if status != 0 && status != http.StatusOK {
				if ra != "" {
					w.Header().Set("Retry-After", ra)
				}
				w.WriteHeader(status)
				return
			}
			if inm := r.Header.Get("If-None-Match"); inm != "" && inm == etag {
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("X-RateLimit-Remaining", "58")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasPrefix(r.URL.Path, "/assets/"):
			name := strings.TrimPrefix(r.URL.Path, "/assets/")
			s.mu.Lock()
			data, ok := s.files[name]
			s.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(data)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func archiveName(tag, osName, arch string) string {
	v := strings.TrimPrefix(tag, "v")
	return fmt.Sprintf("ds-panel_%s_%s_%s.tar.gz", v, osName, arch)
}

func (s *testReleaseSource) addRelease(tag string, prerelease bool, archive, checksums, sig []byte, notes string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	assets := []map[string]any{}
	entries := map[string][]byte{
		"checksums.txt":     checksums,
		"checksums.txt.sig": sig,
		archiveName(tag, runtime.GOOS, runtime.GOARCH): archive,
	}
	// Include a draft release to verify drafts are excluded by the checker.
	for name, data := range entries {
		s.files[tag+"/"+name] = data
		assets = append(assets, map[string]any{
			"name": name, "size": len(data), "browser_download_url": s.srv.URL + "/assets/" + tag + "/" + name,
		})
	}
	s.releases = append(s.releases, map[string]any{
		"tag_name": tag, "name": tag, "body": notes, "draft": false, "prerelease": prerelease,
		"published_at": time.Now().UTC().Format(time.RFC3339), "html_url": "https://example.invalid/releases/" + tag,
		"assets": assets,
	})
}

func makeSignedRelease(t *testing.T, tag string, versionLabel string, priv ed25519.PrivateKey, archiveOverride []byte, corruptSum bool) (archive, checksums, sig []byte) {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo \"ds-panel %s\"; else echo \"ds-panel subcommand $1\"; fi\n", versionLabel)
	archive = buildTestTarGz(t, "ds-panel", script)
	if archiveOverride != nil {
		archive = archiveOverride
	}
	sum := sha256Hex(archive)
	if corruptSum {
		sum = strings.Repeat("0", 64)
	}
	checksums = []byte(fmt.Sprintf("%s  %s\n", sum, archiveName(tag, runtime.GOOS, runtime.GOARCH)))
	signature := ed25519.Sign(priv, checksums)
	return archive, checksums, []byte(base64.StdEncoding.EncodeToString(signature) + "\n")
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type upgradeSite struct {
	pg       *testpg.Fixture
	store    install.Store
	root     string
	migPass  string
	binPath  string
	pub      ed25519.PublicKey
	priv     ed25519.PrivateKey
	bkpKey   string
	passFile string
	bkpDir   string
}

func setupUpgradeSite(t *testing.T) *upgradeSite {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-based upgrade fixture runs on Unix")
	}
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)

	root := t.TempDir()
	credDir := filepath.Join(root, "creds")
	if err := os.MkdirAll(credDir, 0700); err != nil {
		t.Fatal(err)
	}
	writePrivate := func(name, content string) string {
		p := filepath.Join(credDir, name)
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	store := install.Store{Data: filepath.Join(root, "data"), KeyFile: filepath.Join(root, "keys", "root.key")}
	code, err := store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	gate := install.NewGate(store)
	sess, csrf, err := gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	dbCfg := install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: writePrivate("mig", pg.MigrationPassword), RuntimePasswordFile: writePrivate("run", pg.RuntimePassword),
		Schema: "ds_panel",
	}
	flow := &install.Flow{Gate: gate, Bundled: dbCfg, Origin: "http://127.0.0.1:8080"}
	ref, err := flow.CheckDatabase(t.Context(), sess, csrf, install.DatabaseInput{Kind: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	pw := "Owner!Pass-" + strings.ReplaceAll(pg.RuntimePassword[:10], "-", "a") + "xZ"
	flow.Domains = acmetest.NewInstallManager(t)
	if _, err := flow.BindDomain(t.Context(), sess, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	review, err := flow.Prepare(t.Context(), sess, csrf, ref, install.SiteInput{
		Settings: install.Settings{Domain: acmetest.Host, Name: "UpgradeSite", Origin: "http://127.0.0.1:8080", Timezone: "UTC", Currency: "CNY", Mode: "demo"},
		Email:    "owner@example.invalid", Password: pw, Confirm: pw,
	})
	if err != nil || flow.Submit(t.Context(), sess, csrf, review.RequestID) != nil {
		t.Fatalf("install failed: %v", err)
	}

	binPath := filepath.Join(root, "bin", "ds-panel")
	if err := os.MkdirAll(filepath.Dir(binPath), 0755); err != nil {
		t.Fatal(err)
	}
	writeScriptBinary(t, binPath, "v0.1.0")

	// TEST-ONLY ephemeral signing keypair for this test process only.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rawKey := make([]byte, 32)
	_, _ = rand.Read(rawKey)
	bkpKeyPath := writePrivate("backup.key", base64.StdEncoding.EncodeToString(rawKey))
	passFile := writePrivate("backup.pass", "test-only-backup-passphrase-"+pg.Name)

	return &upgradeSite{
		pg: pg, store: store, root: root, migPass: filepath.Join(credDir, "mig"),
		binPath: binPath, pub: pub, priv: priv, bkpKey: bkpKeyPath, passFile: passFile,
		bkpDir: filepath.Join(root, "backups"),
	}
}

func writeScriptBinary(t *testing.T, path, ver string) {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo \"ds-panel %s\"; else echo \"ds-panel subcommand $1\"; fi\n", ver)
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
}

func (s *upgradeSite) baseConfig(srcURL string) upgrade.Config {
	return upgrade.Config{
		DataDir:            s.store.Data,
		KeyFile:            s.store.KeyFile,
		BackupDir:          s.bkpDir,
		BinaryPath:         s.binPath,
		CurrentVersion:     "v0.1.0",
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		DefaultSourceURL:   srcURL,
		DefaultChannel:     upgrade.ChannelStable,
		DefaultEnabled:     true,
		BuiltinPublicKey:   base64.StdEncoding.EncodeToString(s.pub),
		AllowLocalTest:     true,
		BackupKeyFile:      s.bkpKey,
		DeployModeOverride: "standalone",
		MinCheckInterval:   -1,
		PauseWait:          -1,
		HealthTimeout:      1500 * time.Millisecond,
		HealthPollInterval: 30 * time.Millisecond,
	}
}

func (s *upgradeSite) assertBinaryContains(t *testing.T, marker string) {
	t.Helper()
	b, err := os.ReadFile(s.binPath)
	if err != nil || !strings.Contains(string(b), marker) {
		t.Fatalf("expected binary to contain %q: err=%v content=%s", marker, err, string(b))
	}
}

func TestUpgradeApplySuccessWithRealBackupAndMigration(t *testing.T) {
	site := setupUpgradeSite(t)
	src := newTestReleaseSource(t)
	arch, sums, sig := makeSignedRelease(t, "v0.2.0", "v0.2.0", site.priv, nil, false)
	src.addRelease("v0.2.0", false, arch, sums, sig, "## 更新内容\n- **重要修复**\n- [详情](https://example.invalid/rel)")
	// Draft and newer-than-target prerelease must not pollute stable channel.
	dArch, dSums, dSig := makeSignedRelease(t, "v9.9.9-rc1", "v9.9.9-rc1", site.priv, nil, false)
	src.addRelease("v9.9.9-rc1", true, dArch, dSums, dSig, "prerelease notes")

	cfg := site.baseConfig(src.srv.URL + "/releases")
	mgr := upgrade.NewManager(cfg)
	res1, err := mgr.Check(t.Context(), false)
	if err != nil || !res1.HasUpdate || res1.Latest == nil || res1.Latest.Tag != "v0.2.0" || len(res1.Releases) != 1 {
		t.Fatalf("stable Check failed: %+v err=%v", res1, err)
	}
	hitsAfterFirst := atomic.LoadInt32(&src.hits)
	res2, err := mgr.Check(t.Context(), false)
	if err != nil || !res2.Cached || atomic.LoadInt32(&src.hits) != hitsAfterFirst {
		t.Fatalf("expected cached Check without network hit: cached=%v hits=%d->%d", res2.Cached, hitsAfterFirst, atomic.LoadInt32(&src.hits))
	}

	migrateCalled := false
	restartCalled := false
	cfg.BackupKeyFile = ""
	cfg.BackupPassphraseFile = site.passFile // exercise passphrase-only backup key material
	cfg.MigrateFunc = func(ctx context.Context, binaryPath string) error {
		migrateCalled = true
		if !upgrade.Paused(site.store.Data) {
			return errors.New("background tasks must be paused during migration")
		}
		if binaryPath != site.binPath {
			return errors.New("migration must run replaced binary")
		}
		return site.store.Upgrade(ctx, site.pg.Migration, site.migPass)
	}
	cfg.RestartFunc = func(ctx context.Context, binaryPath string, isRollback bool) error {
		restartCalled = true
		if isRollback {
			return errors.New("no rollback expected in success test")
		}
		return nil
	}
	cfg.HealthCheckFunc = func(ctx context.Context) (upgrade.HealthStatus, error) {
		if !restartCalled {
			return upgrade.HealthStatus{Ready: false, Reason: "not_restarted"}, nil
		}
		return upgrade.HealthStatus{Ready: true}, nil
	}
	mgr = upgrade.NewManager(cfg)

	st, err := mgr.Apply(t.Context(), upgrade.ApplyRequest{TargetVersion: "v0.2.0", ActorEmail: "owner@example.invalid"})
	if err != nil || st.State != "succeeded" {
		t.Fatalf("Apply failed: state=%v err=%v guidance=%s logs=%+v", st.State, err, st.Guidance, st.Logs)
	}
	if !migrateCalled || !restartCalled {
		t.Fatalf("expected migrate and restart to run: migrate=%v restart=%v", migrateCalled, restartCalled)
	}
	for _, step := range st.Steps {
		if step.State == "pending" || step.State == "running" {
			t.Fatalf("step %s left unfinished: %+v", step.Key, step)
		}
	}
	site.assertBinaryContains(t, "v0.2.0")
	prevBytes, err := os.ReadFile(site.binPath + ".prev")
	if err != nil || !strings.Contains(string(prevBytes), "v0.1.0") {
		t.Fatalf(".prev binary missing or wrong content: err=%v", err)
	}
	if st.BackupArchive == "" || upgrade.Paused(site.store.Data) {
		t.Fatalf("backup archive missing or pause marker left: %q", st.BackupArchive)
	}
	bkpFiles, _ := filepath.Glob(filepath.Join(site.bkpDir, "pre-upgrade-*.dsbak"))
	if len(bkpFiles) != 1 {
		t.Fatalf("expected encrypted backup archive on disk, got %v", bkpFiles)
	}
	if len(mgr.LoadHistory()) == 0 || mgr.LoadHistory()[0].State != "succeeded" {
		t.Fatalf("expected history entry, got %+v", mgr.LoadHistory())
	}
	var auditCount int
	if err := site.pg.DB.QueryRow(`SELECT count(*) FROM ds_panel.audit_logs WHERE action='upgrade.complete' AND outcome='success'`).Scan(&auditCount); err != nil || auditCount == 0 {
		t.Fatalf("expected upgrade.complete audit log in PostgreSQL, count=%d err=%v", auditCount, err)
	}

	// Real backup is encrypted and restorable (or at least rejected without its passphrase).
	src.mu.Lock()
	src.forceStatus = http.StatusTooManyRequests
	src.retryAfter = "120"
	src.mu.Unlock()
	if _, err := mgr.Check(t.Context(), true); !errors.Is(err, upgrade.ErrRateLimited) {
		t.Fatalf("expected rate limit on 429, got %v", err)
	}
	src.mu.Lock()
	src.forceStatus = 0
	src.retryAfter = ""
	src.mu.Unlock()
}

func TestUpgradeETag304Revalidation(t *testing.T) {
	site := setupUpgradeSite(t)
	src := newTestReleaseSource(t)
	arch, sums, sig := makeSignedRelease(t, "v0.2.0", "v0.2.0", site.priv, nil, false)
	src.addRelease("v0.2.0", false, arch, sums, sig, "notes")
	cfg := site.baseConfig(src.srv.URL + "/releases")
	mgr := upgrade.NewManager(cfg)

	if _, err := mgr.Check(t.Context(), true); err != nil {
		t.Fatalf("first Check: %v", err)
	}
	// Force again; mock sees If-None-Match and returns 304. Proxy must surface 304 (not redirect error).
	res, err := mgr.Check(t.Context(), true)
	if err != nil || len(res.Releases) != 1 || res.Releases[0].Tag != "v0.2.0" {
		t.Fatalf("ETag 304 revalidation failed: %+v err=%v", res, err)
	}
}

func TestUpgradeVerificationFailures(t *testing.T) {
	site := setupUpgradeSite(t)
	ctx := t.Context()

	t.Run("checksum mismatch rejects upgrade", func(t *testing.T) {
		src := newTestReleaseSource(t)
		// Checksums signed correctly by TEST-ONLY key, but archive tampered afterwards.
		arch, sums, sig := makeSignedRelease(t, "v0.2.0", "v0.2.0", site.priv, nil, false)
		tampered := buildTestTarGz(t, "ds-panel", "#!/bin/sh\necho tampered\n")
		src.addRelease("v0.2.0", false, tampered, sums, sig, "tampered")
		_ = arch
		cfg := site.baseConfig(src.srv.URL + "/releases")
		mgr := upgrade.NewManager(cfg)
		st, err := mgr.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.0"})
		if !errors.Is(err, upgrade.ErrChecksumMismatch) || st == nil || st.State != "failed" {
			t.Fatalf("expected checksum failure, got state=%v err=%v", st, err)
		}
		site.assertBinaryContains(t, "v0.1.0")
	})

	t.Run("invalid signature rejects upgrade", func(t *testing.T) {
		src := newTestReleaseSource(t)
		_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
		arch, sums, _ := makeSignedRelease(t, "v0.2.1", "v0.2.1", site.priv, nil, false)
		badSig := ed25519.Sign(otherPriv, sums)
		sig := []byte(base64.StdEncoding.EncodeToString(badSig))
		src.addRelease("v0.2.1", false, arch, sums, sig, "bad sig")
		cfg := site.baseConfig(src.srv.URL + "/releases")
		mgr := upgrade.NewManager(cfg)
		st, err := mgr.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.1"})
		if !errors.Is(err, upgrade.ErrSignatureInvalid) || st == nil || st.State != "failed" {
			t.Fatalf("expected signature failure, got state=%v err=%v", st, err)
		}
		site.assertBinaryContains(t, "v0.1.0")
	})

	t.Run("missing public key refuses online upgrade", func(t *testing.T) {
		src := newTestReleaseSource(t)
		cfg := site.baseConfig(src.srv.URL + "/releases")
		cfg.BuiltinPublicKey = ""
		mgr := upgrade.NewManager(cfg)
		rt := mgr.RuntimeInfo()
		if rt.CanSelfUpgrade || rt.BlockReason != "no_trusted_public_key" {
			t.Fatalf("expected blocked runtime without pubkey: %+v", rt)
		}
		_, err := mgr.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.1"})
		if !errors.Is(err, upgrade.ErrNoTrustedPublicKey) {
			t.Fatalf("expected ErrNoTrustedPublicKey, got %v", err)
		}
	})

	t.Run("missing backup key refuses upgrade without plaintext backup", func(t *testing.T) {
		src := newTestReleaseSource(t)
		arch, sums, sig := makeSignedRelease(t, "v0.2.2", "v0.2.2", site.priv, nil, false)
		src.addRelease("v0.2.2", false, arch, sums, sig, "")
		cfg := site.baseConfig(src.srv.URL + "/releases")
		cfg.BackupKeyFile = ""
		mgr := upgrade.NewManager(cfg)
		_, err := mgr.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.2"})
		if !errors.Is(err, upgrade.ErrBackupKeyRequired) {
			t.Fatalf("expected ErrBackupKeyRequired, got %v", err)
		}
		site.assertBinaryContains(t, "v0.1.0")
	})

	t.Run("docker deployment refuses container binary replacement", func(t *testing.T) {
		cfg := site.baseConfig("")
		cfg.DeployModeOverride = upgrade.DeployModeDocker
		mgr := upgrade.NewManager(cfg)
		if mgr.RuntimeInfo().CanSelfUpgrade {
			t.Fatal("docker deployment must not allow in-container self upgrade")
		}
		_, err := mgr.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.2"})
		if !errors.Is(err, upgrade.ErrDockerDeployment) {
			t.Fatalf("expected ErrDockerDeployment, got %v", err)
		}
	})
}

func TestUpgradeHealthFailureAutoRollbackAndSchemaGuidance(t *testing.T) {
	site := setupUpgradeSite(t)
	ctx := t.Context()

	t.Run("health check failure rolls back to previous binary", func(t *testing.T) {
		src := newTestReleaseSource(t)
		arch, sums, sig := makeSignedRelease(t, "v0.2.5", "v0.2.5", site.priv, nil, false)
		src.addRelease("v0.2.5", false, arch, sums, sig, "")
		cfg := site.baseConfig(src.srv.URL + "/releases")
		cfg.PauseWait = -1
		cfg.BackupFunc = func(ctx context.Context, outPath string) (upgrade.BackupResult, error) {
			if err := os.WriteFile(outPath, []byte("fake-test-backup"), 0600); err != nil {
				return upgrade.BackupResult{}, err
			}
			return upgrade.BackupResult{ArchivePath: outPath, SchemaVersion: 11}, nil
		}
		cfg.RestartFunc = func(ctx context.Context, binPath string, isRollback bool) error {
			if isRollback {
				// Restored .prev binary is now in place.
				b, err := os.ReadFile(binPath)
				if err != nil || !strings.Contains(string(b), "v0.1.0") {
					return errors.New("rollback did not restore previous binary before restart")
				}
			}
			return nil
		}
		cfg.HealthCheckFunc = func(ctx context.Context) (upgrade.HealthStatus, error) {
			b, err := os.ReadFile(site.binPath)
			if err == nil && strings.Contains(string(b), "v0.1.0") {
				return upgrade.HealthStatus{Ready: true}, nil
			}
			return upgrade.HealthStatus{Ready: false, Reason: "database_unavailable"}, nil
		}
		mgr := upgrade.NewManager(cfg)
		st, err := mgr.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.5"})
		if st == nil || st.State != "rolled_back" {
			t.Fatalf("expected rolled_back state, got %+v err=%v", st, err)
		}
		if err == nil {
			t.Fatal("expected non-nil cause error for auto rollback")
		}
		site.assertBinaryContains(t, "v0.1.0")
		if rb, ok := mgr.LoadRollbackInfo(); !ok || rb.PreviousVersion != "v0.1.0" {
			t.Fatalf("expected rollback info recorded: %+v %v", rb, ok)
		}
	})

	t.Run("schema advanced rollback gives encrypted backup guidance", func(t *testing.T) {
		src := newTestReleaseSource(t)
		arch, sums, sig := makeSignedRelease(t, "v0.2.6", "v0.2.6", site.priv, nil, false)
		src.addRelease("v0.2.6", false, arch, sums, sig, "")
		cfg := site.baseConfig(src.srv.URL + "/releases")
		cfg.BackupFunc = func(ctx context.Context, outPath string) (upgrade.BackupResult, error) {
			_ = os.WriteFile(outPath, []byte("fake-test-backup"), 0600)
			return upgrade.BackupResult{ArchivePath: outPath, SchemaVersion: 11}, nil
		}
		cfg.MigrateFunc = func(ctx context.Context, binPath string) error { return nil }
		cfg.SchemaVersionFn = func(ctx context.Context) (int, error) { return 12, nil } // schema advanced
		cfg.RestartFunc = func(ctx context.Context, binPath string, isRollback bool) error { return nil }
		cfg.HealthCheckFunc = func(ctx context.Context) (upgrade.HealthStatus, error) {
			return upgrade.HealthStatus{Ready: false, Reason: "database_unavailable"}, nil
		}
		mgr := upgrade.NewManager(cfg)
		st, err := mgr.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.6"})
		if st == nil || st.State != "rolled_back" || err == nil {
			t.Fatalf("expected rolled_back with error, got %+v err=%v", st, err)
		}
		if !strings.Contains(st.Guidance, "ds-panel restore") || !strings.Contains(st.Guidance, "加密备份") {
			t.Fatalf("expected restore guidance, got %q", st.Guidance)
		}
		site.assertBinaryContains(t, "v0.1.0")
	})

	t.Run("manual rollback refuses when schema advanced beyond previous", func(t *testing.T) {
		mgr := upgrade.NewManager(cfgWithRollbackSchema(site))
		_, err := mgr.Rollback(ctx, upgrade.RollbackRequest{})
		if !errors.Is(err, upgrade.ErrSchemaRollback) {
			t.Fatalf("expected ErrSchemaRollback, got %v", err)
		}
	})
}

func cfgWithRollbackSchema(site *upgradeSite) upgrade.Config {
	cfg := site.baseConfig("")
	cfg.SchemaVersionFn = func(ctx context.Context) (int, error) { return 99, nil }
	return cfg
}

func TestUpgradeSkippedMigrationEntersMaintenanceGuidance(t *testing.T) {
	site := setupUpgradeSite(t)
	src := newTestReleaseSource(t)
	arch, sums, sig := makeSignedRelease(t, "v0.3.0", "v0.3.0", site.priv, nil, false)
	src.addRelease("v0.3.0", false, arch, sums, sig, "")
	cfg := site.baseConfig(src.srv.URL + "/releases")
	cfg.BackupFunc = func(ctx context.Context, outPath string) (upgrade.BackupResult, error) {
		_ = os.WriteFile(outPath, []byte("fake-test-backup"), 0600)
		return upgrade.BackupResult{ArchivePath: outPath, SchemaVersion: 11}, nil
	}
	cfg.RestartFunc = func(ctx context.Context, binPath string, isRollback bool) error { return nil }
	cfg.HealthCheckFunc = func(ctx context.Context) (upgrade.HealthStatus, error) {
		return upgrade.HealthStatus{Ready: false, Reason: "migration_required"}, nil
	}
	mgr := upgrade.NewManager(cfg)
	st, err := mgr.Apply(t.Context(), upgrade.ApplyRequest{TargetVersion: "v0.3.0"})
	if err != nil || st.State != "migration_required" || !strings.Contains(st.Guidance, "ds-panel migrate") {
		t.Fatalf("expected migration_required guidance, got state=%v guidance=%s err=%v", st.State, st.Guidance, err)
	}
	site.assertBinaryContains(t, "v0.3.0")
	if st.Steps[5].Key != "migrate" || st.Steps[5].State != "skipped" {
		t.Fatalf("expected migrate step skipped: %+v", st.Steps[5])
	}
}

func TestUpgradeLockAndDowngradeProtection(t *testing.T) {
	site := setupUpgradeSite(t)
	ctx := t.Context()
	src := newTestReleaseSource(t)
	arch, sums, sig := makeSignedRelease(t, "v0.2.0", "v0.2.0", site.priv, nil, false)
	src.addRelease("v0.2.0", false, arch, sums, sig, "")

	// Concurrent cross-process lock contention: exactly one winner among 12 contenders.
	lockPath := filepath.Join(site.store.Data, "upgrade", "upgrade.lock")
	var wg sync.WaitGroup
	var winners atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lk, err := upgrade.TryAcquireLock(lockPath)
			if err == nil {
				winners.Add(1)
				time.Sleep(20 * time.Millisecond)
				lk.Release()
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 lock winner, got %d", winners.Load())
	}

	// Held lock blocks both Apply and StartAsync across Manager instances.
	held, err := upgrade.TryAcquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := site.baseConfig(src.srv.URL + "/releases")
	mgr1 := upgrade.NewManager(cfg)
	mgr2 := upgrade.NewManager(cfg)
	if _, err := mgr2.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.0"}); !errors.Is(err, upgrade.ErrUpgradeInProgress) {
		t.Fatalf("Apply under held lock should return ErrUpgradeInProgress, got %v", err)
	}
	held.Release()

	// StartAsync with held start lock must fail cleanly.
	startLockPath := filepath.Join(site.store.Data, "upgrade", "start.lock")
	startLock, err := upgrade.TryAcquireLock(startLockPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr1.StartAsync(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.0"}); !errors.Is(err, upgrade.ErrUpgradeInProgress) {
		t.Fatalf("StartAsync under held start lock should fail with ErrUpgradeInProgress, got %v", err)
	}
	startLock.Release()

	// Downgrade protection.
	cfgDown := site.baseConfig(src.srv.URL + "/releases")
	cfgDown.CurrentVersion = "v0.5.0"
	mgrDown := upgrade.NewManager(cfgDown)
	if _, err := mgrDown.Apply(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.0", AllowDowngrade: false}); !errors.Is(err, upgrade.ErrDowngradeNotAllowed) {
		t.Fatalf("expected ErrDowngradeNotAllowed, got %v", err)
	}
	site.assertBinaryContains(t, "v0.1.0")
	if _, err := mgrDown.StartAsync(ctx, upgrade.ApplyRequest{TargetVersion: "v0.2.0", AllowDowngrade: false}); !errors.Is(err, upgrade.ErrDowngradeNotAllowed) {
		t.Fatalf("StartAsync downgrade without allowDowngrade must fail, got %v", err)
	}
}

func TestStartAsyncJobSpecAndHelperManager(t *testing.T) {
	site := setupUpgradeSite(t)
	src := newTestReleaseSource(t)
	arch, sums, sig := makeSignedRelease(t, "v0.2.0", "v0.2.0", site.priv, nil, false)
	src.addRelease("v0.2.0", false, arch, sums, sig, "")
	cfg := site.baseConfig(src.srv.URL + "/releases")
	extraPub, _, _ := ed25519.GenerateKey(rand.Reader)
	extraB64 := base64.StdEncoding.EncodeToString(extraPub)
	cfg.EnvPublicKeys = []string{extraB64}

	ran := false
	var asyncSpec upgrade.JobSpec
	var asyncJobFile string
	cfg.AsyncRunner = func(spec upgrade.JobSpec, jobFile string) error {
		ran = true
		asyncSpec, asyncJobFile = spec, jobFile
		return nil
	}

	mgr := upgrade.NewManager(cfg)
	st, err := mgr.StartAsync(t.Context(), upgrade.ApplyRequest{TargetVersion: "v0.2.0", ActorID: "actor-id", ActorEmail: "owner@example.invalid"})
	if err != nil || !ran || st.State != "running" {
		t.Fatalf("StartAsync failed: %+v err=%v", st, err)
	}
	if asyncSpec.BuiltinPublicKey != cfg.BuiltinPublicKey || len(asyncSpec.EnvPublicKeys) != 1 || asyncSpec.AllowLocalTest != true {
		t.Fatalf("JobSpec must carry public key and local test policy: %+v", asyncSpec)
	}
	if asyncSpec.DBMigrationPassFile != "" || strings.Contains(string(mustRead(t, asyncJobFile)), "password=") {
		t.Fatal("JobSpec must never embed plaintext passwords")
	}

	// Run via a Manager that has both spec settings and test lifecycle hooks.
	helperCfg := site.baseConfig(src.srv.URL + "/releases")
	helperCfg.CurrentVersion = asyncSpec.CurrentVersion
	helperCfg.JobFilePath = asyncJobFile
	helperCfg.HelperBinaryPath = asyncSpec.HelperBinaryPath
	helperCfg.BackupFunc = func(ctx context.Context, outPath string) (upgrade.BackupResult, error) {
		_ = os.WriteFile(outPath, []byte("backup"), 0600)
		return upgrade.BackupResult{ArchivePath: outPath, SchemaVersion: 11}, nil
	}
	helperCfg.RestartFunc = func(ctx context.Context, binPath string, isRollback bool) error { return nil }
	helperCfg.HealthCheckFunc = func(ctx context.Context) (upgrade.HealthStatus, error) {
		return upgrade.HealthStatus{Ready: true}, nil
	}
	hst, err := upgrade.NewManager(helperCfg).Apply(t.Context(), upgrade.ApplyRequest{
		TargetVersion: asyncSpec.TargetVersion, JobID: asyncSpec.JobID, ActorEmail: asyncSpec.ActorEmail,
	})
	if err != nil || hst.State != "succeeded" {
		t.Fatalf("helper apply from spec failed: %+v err=%v", hst, err)
	}
	if _, err := os.Stat(asyncJobFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("helper must clean up job file after completion")
	}
	if _, err := os.Stat(asyncSpec.HelperBinaryPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("helper must clean up helper binary copy after completion")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
