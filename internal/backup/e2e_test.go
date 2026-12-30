package backup_test

import (
	"archive/tar"
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/domains/acmetest"
	httpapi "ds-panel/internal/http"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/testpg"
	"github.com/lib/pq"
)

const testOrigin = "http://127.0.0.1:8080"

type siteFixture struct {
	pg       *testpg.Fixture
	store    install.Store
	origin   string
	password string
	handler  http.Handler
	dbSchema string
}

type apiClient struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
	csrf   string
}

func (c *apiClient) call(method, path string, body any, idemKey string, want int) map[string]any {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, testOrigin+path, reader)
	r.RemoteAddr = "127.0.0.1:52500"
	r.Header.Set("Origin", testOrigin)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if idemKey != "" {
		r.Header.Set("Idempotency-Key", idemKey)
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	if c.csrf != "" {
		r.Header.Set("X-CSRF-Token", c.csrf)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != want {
		c.t.Fatalf("%s %s expected %d got %d: %s", method, path, want, w.Code, w.Body.String()[:min(300, w.Body.Len())])
	}
	if cookies := w.Result().Cookies(); len(cookies) > 0 {
		c.cookie = cookies[0]
	}
	out := map[string]any{}
	if w.Body.Len() > 0 && w.Body.String() != "" {
		_ = json.Unmarshal(w.Body.Bytes(), &out)
	}
	if csrf, ok := out["csrf"].(string); ok && csrf != "" {
		c.csrf = csrf
	}
	return out
}

func privateFile(t *testing.T, dir, content string) string {
	t.Helper()
	f, err := os.CreateTemp(dir, "cred-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Chmod(0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return f.Name()
}

func setupSite(t *testing.T) *siteFixture {
	t.Helper()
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
		PasswordFile: privateFile(t, credDir, pg.MigrationPassword), RuntimePasswordFile: privateFile(t, credDir, pg.RuntimePassword),
		Schema: "ds_panel",
	}
	flow := &install.Flow{Gate: gate, Bundled: dbCfg, Origin: testOrigin}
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
		Settings: install.Settings{Domain: acmetest.Host, Name: "BackupSite", Origin: testOrigin, Timezone: "UTC", Currency: "CNY", Mode: "demo"},
		Email:    "owner@example.invalid", Password: pw, Confirm: pw,
	})
	if err != nil || flow.Submit(t.Context(), sess, csrf, review.RequestID) != nil {
		t.Fatalf("install failed: %v", err)
	}
	access, err := httpapi.ParseAccess(testOrigin, "")
	if err != nil {
		t.Fatal(err)
	}
	h := httpapi.New(httpapi.Config{Gate: install.NewGate(store), Access: access, DemoTopUp: true})
	return &siteFixture{pg: pg, store: store, origin: testOrigin, password: pw, handler: h, dbSchema: "ds_panel"}
}

func (s *siteFixture) sourceDBTarget() backup.DBTarget {
	return backup.DBTarget{
		Address: s.pg.Address, Name: s.pg.Name, Schema: s.dbSchema,
		User: s.pg.Migration, Password: s.pg.MigrationPassword, RuntimeUser: s.pg.Runtime, TLS: "disable",
	}
}

func (s *siteFixture) seedBusiness(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	c := &apiClient{t: t, h: s.handler}
	c.call("GET", "/api/v1/auth/session", nil, "", 200)
	c.call("POST", "/api/v1/auth/login", map[string]string{"email": "owner@example.invalid", "password": s.password}, "", 200)
	c.call("POST", "/api/v1/auth/reauth", map[string]string{"password": s.password}, "", 200)

	acc := c.call("POST", "/api/v1/admin/upstreams", map[string]any{
		"name": "Mock Backup Upstream", "pluginId": "mock", "status": "enabled", "syncMinutes": 15,
		"mock": map[string]any{"mode": "immediate", "delaySeconds": 0, "supportsResume": true, "supportsLookup": true},
	}, "", 200)["id"].(string)
	prod := c.call("POST", "/api/v1/admin/products", map[string]any{
		"sku": "BK-VM-1", "name": "Backup VM", "optionsSchema": map[string]any{"cpu": []string{"2c"}},
	}, "", 200)["id"].(string)
	c.call("POST", "/api/v1/admin/mappings", map[string]any{
		"productId": prod, "accountId": acc, "remoteSku": "MOCK-BK", "optionMap": map[string]any{"cpu": "cpu"},
	}, "", 200)
	c.call("POST", "/api/v1/admin/prices", map[string]any{
		"productId": prod, "cycle": "month", "amountMinor": "3000", "renewMinor": "3000", "currency": "CNY",
	}, "", 200)
	c.call("POST", "/api/v1/admin/products/status", map[string]any{"id": prod, "version": 1, "status": "published"}, "", 200)

	c.call("POST", "/api/v1/me/wallet/topup", map[string]any{"amountMinor": "50000"}, "seed-topup-1", 200)
	q := c.call("POST", "/api/v1/quotes", map[string]any{"productId": prod, "cycle": "month", "options": map[string]any{"cpu": "2c"}}, "", 200)["quote"].(map[string]any)
	ord := c.call("POST", "/api/v1/orders", map[string]any{"quoteId": q["id"]}, "seed-order-1", 200)["order"].(map[string]any)
	c.call("POST", "/api/v1/orders/balance", map[string]any{"id": ord["id"], "version": 1}, "seed-pay-1", 200)

	// Run only the outbox worker once so the paid order creates a queued service operation,
	// then create a fresh topup outbox backlog without draining it.
	dep := &install.Deployment{Store: s.store, Origin: s.origin}
	run, err := dep.Current(ctx)
	if err != nil || run == nil {
		t.Fatalf("source runtime unavailable: %v", err)
	}
	if err := (platform.Worker{DB: run.DB}).Drain(ctx); err != nil {
		dep.Close()
		t.Fatalf("outbox drain: %v", err)
	}
	dep.Close()

	c.call("POST", "/api/v1/me/wallet/topup", map[string]any{"amountMinor": "5000"}, "seed-topup-2", 200)

	// Private attachments, plugin packages and a decoy .key file in data dir.
	attDir := filepath.Join(s.store.Data, "attachments")
	pluginDir := filepath.Join(s.store.Data, "plugins", "demo-ext", "1.0.0")
	if err := os.MkdirAll(attDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attDir, "blob-1"), []byte("PRIVATE-ATTACHMENT-BYTES"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "package.zip"), []byte("FAKE-ZIP-PACKAGE-BYTES"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attDir, "decoy.key"), []byte("DECOY-KEY-CONTENT-NEVER-BACKUP"), 0600); err != nil {
		t.Fatal(err)
	}
}

func targetDB(t *testing.T) (*testpg.Fixture, backup.DBTarget) {
	t.Helper()
	pg, err := testpg.Open(os.Getenv("DS_TEST_PG_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	return pg, backup.DBTarget{
		Address: pg.Address, Name: pg.Name, Schema: "ds_panel",
		User: pg.Migration, Password: pg.MigrationPassword,
		RuntimeUser: pg.Runtime, RuntimePassword: pg.RuntimePassword, TLS: "disable",
	}
}

func assertMode0600(t *testing.T, path string) {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		t.Fatalf("expected regular 0600 file at %s, got %v %v", path, st, err)
	}
}

func TestEncryptedBackupAndIsolatedRestore(t *testing.T) {
	s := setupSite(t)
	s.seedBusiness(t)
	ctx := t.Context()

	passFile := privateFile(t, t.TempDir(), "backup-passphrase-42\n")
	out := filepath.Join(t.TempDir(), "snap.dsbak")

	// Unencrypted requires explicit opt-in.
	if _, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: s.store.Data, OutPath: filepath.Join(t.TempDir(), "plain.dsbak"), DB: s.sourceDBTarget(),
	}); err == nil {
		t.Fatal("unencrypted backup without opt-in succeeded")
	}

	manifest, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: s.store.Data, RootKeyFile: s.store.KeyFile, OutPath: out,
		PassphraseFile: passFile, DB: s.sourceDBTarget(),
	})
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	assertMode0600(t, out)
	assertMode0600(t, filepath.Join(s.store.Data, backup.LastBackupFileName))
	info, ok := backup.ReadLastBackup(s.store.Data)
	if !ok || info.SiteID != manifest.SiteID || !info.Encrypted || time.Since(info.LastBackupAt) > time.Minute {
		t.Fatal("last-backup metadata missing or stale")
	}
	// Decoy key file never archived: verify via unencrypted snapshot scan below too.

	tgtPG, tgtDB := targetDB(t)
	targetRoot := t.TempDir()
	targetData := filepath.Join(targetRoot, "restored-data")
	targetKey := filepath.Join(targetRoot, "site-root.key")
	restoredManifest, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: out, DataDir: targetData, TargetKeyFile: targetKey,
		PassphraseFile: passFile, DB: tgtDB,
	})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restoredManifest.SiteID != manifest.SiteID || !backup.Paused(targetData) {
		t.Fatal("restored site_id mismatch or not paused")
	}
	assertMode0600(t, filepath.Join(targetData, backup.PauseFileName))
	assertMode0600(t, filepath.Join(targetData, "state", "runtime.enc"))
	assertMode0600(t, filepath.Join(targetData, "state", "install.lock"))
	assertMode0600(t, filepath.Join(targetData, "state", "bootstrap.guard"))
	assertMode0600(t, targetKey)
	pm, ok := backup.ReadPauseMarker(targetData)
	if !ok || pm.SourceSHA256 == "" || pm.Reason == "" {
		t.Fatal("pause marker content incomplete")
	}
	if _, err := os.Stat(filepath.Join(targetData, "attachments", "decoy.key")); !os.IsNotExist(err) {
		t.Fatal("decoy key file was restored")
	}

	// Verify restored balances, double-entry integrity and pending counts directly in PG.
	qs := pq.QuoteIdentifier("ds_panel")
	var srcUserBal, dstUserBal int64
	if err := s.pg.DB.QueryRow("SELECT balance_minor FROM " + qs + ".accounts WHERE owner_type='user' ORDER BY owner_id LIMIT 1").Scan(&srcUserBal); err != nil {
		t.Fatal(err)
	}
	if err := tgtPG.DB.QueryRow("SELECT balance_minor FROM " + qs + ".accounts WHERE owner_type='user' ORDER BY owner_id LIMIT 1").Scan(&dstUserBal); err != nil || srcUserBal != dstUserBal || srcUserBal <= 0 {
		t.Fatalf("user balance mismatch: src=%d dst=%d err=%v", srcUserBal, dstUserBal, err)
	}
	var badTxn int
	if err := tgtPG.DB.QueryRow("SELECT count(*) FROM (SELECT txn_id FROM " + qs + ".ledger_entries GROUP BY txn_id HAVING count(*)<2 OR sum(delta_minor)<>0) x").Scan(&badTxn); err != nil || badTxn != 0 {
		t.Fatalf("unbalanced postings in restored DB: %d %v", badTxn, err)
	}
	var badAcct int
	if err := tgtPG.DB.QueryRow("SELECT count(*) FROM (SELECT a.id FROM " + qs + ".accounts a LEFT JOIN " + qs + ".ledger_entries e ON e.account_id=a.id GROUP BY a.id,a.balance_minor HAVING sum(e.delta_minor)<>a.balance_minor) x").Scan(&badAcct); err != nil || badAcct != 0 {
		t.Fatalf("account snapshot mismatch: %d %v", badAcct, err)
	}
	var jobsQ, opsQ, svcs int
	if err := tgtPG.DB.QueryRow("SELECT (SELECT count(*) FROM "+qs+".jobs WHERE status IN ('queued','running','review')), (SELECT count(*) FROM "+qs+".service_operations WHERE state IN ('queued','running','pending','checking','uncertain')), (SELECT count(*) FROM "+qs+".services)").Scan(&jobsQ, &opsQ, &svcs); err != nil {
		t.Fatal(err)
	}
	if int64(jobsQ) != manifest.Pending.OutboxJobs || int64(opsQ) != manifest.Pending.UpstreamOperations || int64(svcs) != manifest.Pending.Services ||
		jobsQ == 0 || opsQ == 0 {
		t.Fatalf("pending mismatch: jobs=%d/%d ops=%d/%d svcs=%d/%d", jobsQ, manifest.Pending.OutboxJobs, opsQ, manifest.Pending.UpstreamOperations, svcs, manifest.Pending.Services)
	}
	// Runtime privilege surface must match source exactly (table- and column-level).
	colPrivSet := func(db *sql.DB, role string) map[string]bool {
		rows, err := db.Query("SELECT table_name, column_name, privilege_type FROM information_schema.column_privileges WHERE table_schema='ds_panel' AND grantee=$1", role)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var a, b, c string
			_ = rows.Scan(&a, &b, &c)
			out[a+"."+b+":"+c] = true
		}
		return out
	}
	srcPrivs := colPrivSet(s.pg.DB, s.pg.Runtime)
	dstPrivs := colPrivSet(tgtPG.DB, tgtDB.RuntimeUser)
	for k := range srcPrivs {
		if !dstPrivs[k] {
			t.Errorf("restored runtime missing privilege %s", k)
		}
	}
	for k := range dstPrivs {
		if !srcPrivs[k] {
			t.Errorf("restored runtime over-granted privilege %s", k)
		}
	}

	attBytes, err := os.ReadFile(filepath.Join(targetData, "attachments", "blob-1"))
	if err != nil || string(attBytes) != "PRIVATE-ATTACHMENT-BYTES" {
		var listed []string
		_ = filepath.Walk(targetData, func(p string, st os.FileInfo, e error) error {
			if e == nil && !st.IsDir() {
				r, _ := filepath.Rel(targetData, p)
				listed = append(listed, r)
			}
			return nil
		})
		t.Fatalf("private attachment not restored verbatim: %q err=%v files=%v manifestFiles=%v", string(attBytes), err, listed, manifest.Files)
	}

	// Vault roundtrip under restored root key and Deployment.Current acceptance.
	dep := &install.Deployment{Store: install.Store{Data: targetData, KeyFile: targetKey}, Origin: "https://" + acmetest.Host}
	defer dep.Close()
	run, err := dep.Current(ctx)
	if err != nil || run == nil || run.SiteID != manifest.SiteID {
		t.Fatalf("restored Deployment.Current failed: %v", err)
	}
	nonce, ct, err := run.Vault.SealSecret("restore-check", []byte("secret-payload"))
	if err != nil {
		t.Fatal(err)
	}
	opened, err := run.Vault.OpenSecret("restore-check", nonce, ct)
	if err != nil || string(opened) != "secret-payload" {
		t.Fatal("vault roundtrip failed on restored site")
	}

	// Root key file is never part of the archive (check unencrypted tar bytes too).
	plainOut := filepath.Join(t.TempDir(), "plain.dsbak")
	if _, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: s.store.Data, OutPath: plainOut, AllowUnencrypted: true, DB: s.sourceDBTarget(),
	}); err != nil {
		t.Fatal(err)
	}
	rawPlain, _ := os.ReadFile(plainOut)
	rootKeyBytes, _ := os.ReadFile(s.store.KeyFile)
	if bytes.Contains(rawPlain, rootKeyBytes) || bytes.Contains(rawPlain, []byte("DECOY-KEY-CONTENT-NEVER-BACKUP")) {
		t.Fatal("root or decoy key material leaked into unencrypted archive")
	}
	// Unencrypted archive can also be restored into fresh isolated targets.
	_, plainTgtDB := targetDB(t)
	plainDataDir := filepath.Join(t.TempDir(), "plain-restored")
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: plainOut, DataDir: plainDataDir, DB: plainTgtDB, AllowUnencrypted: true,
	}); err != nil {
		t.Fatalf("unencrypted restore: %v", err)
	}
}

func TestRestoreSecurityNegatives(t *testing.T) {
	s := setupSite(t)
	s.seedBusiness(t)
	ctx := t.Context()
	passFile := privateFile(t, t.TempDir(), "right-passphrase-99\n")
	wrongPass := privateFile(t, t.TempDir(), "wrong-passphrase-00\n")
	encOut := filepath.Join(t.TempDir(), "enc.dsbak")
	if _, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: s.store.Data, OutPath: encOut, PassphraseFile: passFile, DB: s.sourceDBTarget(),
	}); err != nil {
		t.Fatal(err)
	}

	// Shared clean target proving failed verifications never touch target DB or dir.
	cleanPG, cleanDBTarget := targetDB(t)
	cleanDataDir := filepath.Join(t.TempDir(), "must-stay-absent")

	assertTargetUntouched := func(label string) {
		t.Helper()
		if _, err := os.Stat(cleanDataDir); !os.IsNotExist(err) {
			t.Fatalf("%s: target data dir was created/modified", label)
		}
		var n int
		if err := cleanPG.DB.QueryRow("SELECT count(*) FROM pg_namespace WHERE nspname='ds_panel'").Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: target schema was written (n=%d, err=%v)", label, n, err)
		}
	}

	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: encOut, DataDir: cleanDataDir, PassphraseFile: wrongPass, DB: cleanDBTarget,
	}); err == nil {
		t.Fatal("wrong passphrase succeeded")
	}
	assertTargetUntouched("wrong passphrase")

	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: encOut, DataDir: cleanDataDir, DB: cleanDBTarget,
	}); err == nil {
		t.Fatal("missing decryption key succeeded on encrypted archive")
	}
	assertTargetUntouched("missing key")

	// Bit-flip tampering in encrypted ciphertext.
	rawEnc, _ := os.ReadFile(encOut)
	rawEnc[len(rawEnc)-40] ^= 0x20
	tamperedEnc := filepath.Join(t.TempDir(), "tampered-enc.dsbak")
	if err := os.WriteFile(tamperedEnc, rawEnc, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: tamperedEnc, DataDir: cleanDataDir, PassphraseFile: passFile, DB: cleanDBTarget,
	}); err == nil {
		t.Fatal("tampered encrypted archive succeeded")
	}
	assertTargetUntouched("tampered ciphertext")

	// Build an unencrypted archive to exercise manifest SHA-256 and path checks.
	plainOut := filepath.Join(t.TempDir(), "plain.dsbak")
	if _, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: s.store.Data, OutPath: plainOut, AllowUnencrypted: true, DB: s.sourceDBTarget(),
	}); err != nil {
		t.Fatal(err)
	}

	// Corrupt one byte of database.pgdump inside the tar while leaving manifest unchanged.
	repack := func(mutate func(map[string][]byte, *[]string)) string {
		inF, err := os.Open(plainOut)
		if err != nil {
			t.Fatal(err)
		}
		defer inF.Close()
		entries := map[string][]byte{}
		var order []string
		tr := tar.NewReader(inF)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(tr)
			entries[hdr.Name] = b
			order = append(order, hdr.Name)
		}
		mutate(entries, &order)
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, name := range order {
			b, ok := entries[name]
			if !ok {
				continue
			}
			if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
			_, _ = tw.Write(b)
		}
		tw.Close()
		p := filepath.Join(t.TempDir(), "repack.tar")
		if err := os.WriteFile(p, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	corruptDump := repack(func(m map[string][]byte, _ *[]string) {
		b := m["database.pgdump"]
		b[len(b)-1] ^= 0x01
	})
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: corruptDump, DataDir: cleanDataDir, DB: cleanDBTarget, AllowUnencrypted: true,
	}); err == nil {
		t.Fatal("corrupted database dump checksum accepted")
	}
	assertTargetUntouched("corrupted dump")

	badFormat := repack(func(m map[string][]byte, _ *[]string) {
		var manifest map[string]any
		_ = json.Unmarshal(m["manifest.json"], &manifest)
		manifest["formatVersion"] = 99
		b, _ := json.Marshal(manifest)
		m["manifest.json"] = b
	})
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: badFormat, DataDir: cleanDataDir, DB: cleanDBTarget, AllowUnencrypted: true,
	}); err == nil {
		t.Fatal("bad formatVersion accepted")
	}
	assertTargetUntouched("bad formatVersion")

	for _, badName := range []string{"../escape.txt", "/tmp/ds-escape-test.txt", "files/../../escape2.txt"} {
		traversalTar := filepath.Join(t.TempDir(), "trav.tar")
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		payload := []byte("evil")
		_ = tw.WriteHeader(&tar.Header{Name: badName, Mode: 0600, Size: int64(len(payload)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(payload)
		tw.Close()
		_ = os.WriteFile(traversalTar, buf.Bytes(), 0600)
		if _, err := backup.Restore(ctx, backup.RestoreOptions{
			ArchivePath: traversalTar, DataDir: cleanDataDir, DB: cleanDBTarget, AllowUnencrypted: true,
		}); err == nil {
			t.Fatalf("path traversal %q accepted", badName)
		}
	}
	if _, err := os.Stat("escape.txt"); !os.IsNotExist(err) {
		t.Fatal("traversal wrote escape.txt")
	}
	assertTargetUntouched("path traversal")

	// Non-empty and already-installed target data directories are refused.
	nonEmpty := t.TempDir()
	_ = os.WriteFile(filepath.Join(nonEmpty, "keep.txt"), []byte("x"), 0600)
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: encOut, DataDir: nonEmpty, PassphraseFile: passFile, DB: cleanDBTarget,
	}); err == nil {
		t.Fatal("non-empty target data directory accepted")
	}
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: encOut, DataDir: s.store.Data, PassphraseFile: passFile, DB: cleanDBTarget,
	}); err == nil {
		t.Fatal("already-installed source data directory accepted")
	}

	// Non-empty target database is refused without touching source.
	sameSourceDB := s.sourceDBTarget()
	sameSourceDB.RuntimePassword = s.pg.RuntimePassword
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: encOut, DataDir: filepath.Join(t.TempDir(), "unused"), PassphraseFile: passFile, DB: sameSourceDB,
	}); err == nil {
		t.Fatal("non-empty source database accepted as restore target")
	}

	// Resume consistency gate: corrupted verification snapshot blocks resume, then clean resume works.
	tgtPG2, tgtDB2 := targetDB(t)
	resData := filepath.Join(t.TempDir(), "res-data")
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: encOut, DataDir: resData, PassphraseFile: passFile, DB: tgtDB2,
	}); err != nil {
		t.Fatal(err)
	}
	snapPath := filepath.Join(resData, "state", "restore-manifest.json")
	origSnap, _ := os.ReadFile(snapPath)
	var snap backup.Manifest
	_ = json.Unmarshal(origSnap, &snap)
	snap.Pending.OutboxJobs += 5
	badSnap, _ := json.Marshal(&snap)
	_ = os.WriteFile(snapPath, badSnap, 0600)
	resumeKey := resData + ".root.key"
	if err := backup.Resume(ctx, resData, resumeKey); err == nil || !backup.Paused(resData) {
		t.Fatal("resume succeeded despite inconsistent manifest and left site unpaused")
	}
	_ = os.WriteFile(snapPath, origSnap, 0600)
	if err := backup.Resume(ctx, resData, resumeKey); err != nil || backup.Paused(resData) {
		t.Fatalf("clean resume failed: %v", err)
	}
	_ = tgtPG2
}
