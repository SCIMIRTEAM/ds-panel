package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/testpg"
	"ds-panel/internal/upstream/resttest"
)

type bmHarness struct {
	b     *browser
	store install.Store
	pg    *testpg.Fixture
}

func bmInstall(t *testing.T, mode string, demoTopUp bool) *bmHarness {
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
	private := func(v string) string {
		p := filepath.Join(t.TempDir(), "credential")
		if os.WriteFile(p, []byte(v), 0600) != nil {
			t.Fatal("credential write")
		}
		return p
	}
	c := config(t)
	c.DemoTopUp = demoTopUp
	c.Database = install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: private(pg.MigrationPassword), RuntimePasswordFile: private(pg.RuntimePassword), Schema: "ds_panel",
	}
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	f := install.Flow{Gate: c.Gate, Bundled: c.Database, Origin: origin}
	ref, err := f.CheckDatabase(t.Context(), s, csrf, install.DatabaseInput{Kind: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, email: "owner@example.invalid", password: rand.Text() + "#a8B"}
	f.Domains = acmetest.NewInstallManager(t)
	if _, err := f.BindDomain(t.Context(), s, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	review, err := f.Prepare(t.Context(), s, csrf, ref, install.SiteInput{
		Settings: install.Settings{Domain: acmetest.Host, Name: "monitor-test", Mode: mode, Currency: "CNY", Origin: origin, Timezone: "UTC"},
		Email:    b.email, Password: b.password, Confirm: b.password,
	})
	if err != nil || f.Submit(t.Context(), s, csrf, review.RequestID) != nil {
		t.Fatalf("bm install failed: %v", err)
	}
	b.h = New(c)
	b.login()
	return &bmHarness{b: b, store: c.Gate.Store, pg: pg}
}

func TestRestorePausedIsolationWorkersCallbacksAndMetrics(t *testing.T) {
	h := bmInstall(t, "demo", true)
	b := h.b
	ctx := t.Context()

	token := randomTestSecret(t)
	restSrv := resttest.New("Authorization", "Bearer "+token)
	defer restSrv.Close()
	restSrv.SetBehavior(resttest.Behavior{Mode: resttest.ModeSync, SupportsLookup: true, SupportsResume: true})

	b.fresh()
	b.do("admin/upstreams/endpoints", data{
		"id": "ep-bm-local", "name": "Local REST Recorder", "baseUrl": restSrv.URL(), "status": "enabled", "allowLocal": true,
	}, 200)
	accID := b.do("admin/upstreams", data{
		"name": "BM REST Account", "pluginId": "generic-rest", "status": "enabled", "syncMinutes": 15,
		"endpointId": "ep-bm-local", "apiSecret": token,
		"rest": data{
			"timeoutSeconds": 3, "authScheme": "bearer", "supportsResume": true, "supportsLookup": true,
			"regionMode": "fixed", "regionCode": "ap-bm-1", "allowedOptionFields": []string{"cpu"},
			"cycleMap":  data{"month": "monthly", "quarter": "quarterly", "year": "annual"},
			"statusMap": data{"running": "active", "paused": "suspended", "destroyed": "terminated"},
		},
	}, 200)["id"].(string)
	prodID := b.do("admin/products", data{"name": "BM REST VM", "sku": "BM-VM-1", "optionsSchema": data{"cpu": []string{"2c"}}}, 200)["id"].(string)
	b.do("admin/mappings", data{"productId": prodID, "accountId": accID, "remoteSku": "SKU-BM-2C", "optionMap": data{}}, 200)
	b.do("admin/prices", data{"productId": prodID, "cycle": "month", "amountMinor": "3000", "renewMinor": "3000", "currency": "CNY"}, 200)
	b.do("admin/products/status", data{"id": prodID, "version": 1, "status": "published"}, 200)

	b.money(creditPath, "bm-fund-1", topup("50000"), 200)
	q := b.do("quotes", data{"productId": prodID, "cycle": "month", "options": data{"cpu": "2c"}}, 200)["quote"].(data)
	o := result(t, b.purchase("bm-order-1", data{"quoteId": q["id"]}), 200)["order"].(data)
	b.money(payPath, "bm-pay-1", data{"id": o["id"], "version": 1}, 200)

	// Drain only outbox once to materialize a queued upstream operation, then create fresh outbox backlog.
	dep := &install.Deployment{Store: h.store, Origin: origin}
	run, err := dep.Current(ctx)
	if err != nil || run == nil {
		t.Fatalf("source runtime: %v", err)
	}
	if err := (platform.Worker{DB: run.DB}).Drain(ctx); err != nil {
		t.Fatalf("outbox drain: %v", err)
	}
	dep.Close()
	b.money(creditPath, "bm-fund-2", topup("2000"), 200)

	if restSrv.RequestCount() != 0 {
		t.Fatalf("upstream received requests before restore test: %d", restSrv.RequestCount())
	}
	var srcJobsQ, srcOpsQ int
	if err := h.pg.DB.QueryRow("SELECT (SELECT count(*) FROM ds_panel.jobs WHERE status='queued'), (SELECT count(*) FROM ds_panel.service_operations WHERE state='queued')").Scan(&srcJobsQ, &srcOpsQ); err != nil || srcJobsQ == 0 || srcOpsQ == 0 {
		t.Fatalf("expected pending jobs and ops before backup: jobs=%d ops=%d err=%v", srcJobsQ, srcOpsQ, err)
	}

	passFile := filepath.Join(t.TempDir(), "passphrase")
	_ = os.WriteFile(passFile, []byte("monitor-backup-passphrase\n"), 0600)
	archive := filepath.Join(t.TempDir(), "site.dsbak")
	if _, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: h.store.Data, OutPath: archive, PassphraseFile: passFile,
		DB: backup.DBTarget{
			Address: h.pg.Address, Name: h.pg.Name, Schema: "ds_panel",
			User: h.pg.Migration, Password: h.pg.MigrationPassword, RuntimeUser: h.pg.Runtime, TLS: "disable",
		},
	}); err != nil {
		t.Fatalf("backup: %v", err)
	}

	// Reuse a copy of the original root key (offline escrow model) so Vault secrets still open.
	rootBytes, err := os.ReadFile(h.store.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	pg2, err := testpg.Open(os.Getenv("DS_TEST_PG_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer pg2.Close()

	targetData := filepath.Join(t.TempDir(), "restored-data")
	targetKey := filepath.Join(t.TempDir(), "keys", "restored-root.key")
	if err := os.MkdirAll(filepath.Dir(targetKey), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetKey, rootBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: archive, Origin: origin, DataDir: targetData, TargetKeyFile: targetKey, PassphraseFile: passFile,
		DB: backup.DBTarget{
			Address: pg2.Address, Name: pg2.Name, Schema: "ds_panel",
			User: pg2.Migration, Password: pg2.MigrationPassword,
			RuntimeUser: pg2.Runtime, RuntimePassword: pg2.RuntimePassword, TLS: "disable",
		},
	}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restSrv.RequestCount() != 0 {
		t.Fatal("restore itself made upstream requests")
	}

	metricsToken := "metrics-bearer-token-abcdef123456"
	t.Setenv("METRICS_TOKEN", metricsToken)
	access, err := ParseAccess(origin, "")
	if err != nil {
		t.Fatal(err)
	}
	wctx, wcancel := context.WithCancel(context.Background())
	defer wcancel()
	restoredStore := install.Store{Data: targetData, KeyFile: targetKey}
	h2 := New(Config{Gate: install.NewGate(restoredStore), Access: access, WorkerContext: wctx, DemoTopUp: true})
	httpSrv := httptest.NewServer(h2)
	defer httpSrv.Close()

	client := &http.Client{Timeout: 5 * time.Second}
	httpDo := func(method, path string, body []byte, headers map[string]string) (int, string, http.Header) {
		req, err := http.NewRequest(method, httpSrv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "127.0.0.1:8080"
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		return res.StatusCode, string(b), res.Header
	}

	var baseJobsQ, baseOpsQ int
	if err := pg2.DB.QueryRow("SELECT (SELECT count(*) FROM ds_panel.jobs WHERE status='queued'), (SELECT count(*) FROM ds_panel.service_operations WHERE state='queued')").Scan(&baseJobsQ, &baseOpsQ); err != nil || baseJobsQ != srcJobsQ || baseOpsQ != srcOpsQ {
		t.Fatalf("restored pending counts mismatch before worker run: %d/%d vs %d/%d err=%v", baseJobsQ, baseOpsQ, srcJobsQ, srcOpsQ, err)
	}
	callbackPath := "/api/v1/payments/callback/11111111-1111-4111-8111-111111111111"
	callbackHdr := map[string]string{"Content-Type": "application/json"}

	// Let at least three background worker ticks fire while paused.
	time.Sleep(3300 * time.Millisecond)

	if code, body, _ := httpDo("GET", "/healthz", nil, nil); code != 200 || strings.TrimSpace(body) != `{"ok":true}` {
		t.Fatalf("healthz changed: %d %s", code, body)
	}
	if code, body, _ := httpDo("GET", "/readyz", nil, nil); code != 503 || !strings.Contains(body, `"reason":"restore_paused"`) || strings.Contains(body, targetData) {
		t.Fatalf("paused readyz incorrect: %d %s", code, body)
	}
	if code, body, _ := httpDo("POST", callbackPath, []byte(`{}`), callbackHdr); code != 503 || !strings.Contains(body, "restore_paused") {
		t.Fatalf("payment callback not rejected with 503 while paused: %d %s", code, body)
	}
	if restSrv.RequestCount() != 0 {
		t.Fatalf("paused restored site sent %d external requests", restSrv.RequestCount())
	}
	var afterJobsQ, afterOpsQ int
	if err := pg2.DB.QueryRow("SELECT (SELECT count(*) FROM ds_panel.jobs WHERE status='queued'), (SELECT count(*) FROM ds_panel.service_operations WHERE state='queued')").Scan(&afterJobsQ, &afterOpsQ); err != nil || afterJobsQ != baseJobsQ || afterOpsQ != baseOpsQ {
		t.Fatalf("paused workers consumed outbox or operations: %d/%d -> %d/%d", baseJobsQ, baseOpsQ, afterJobsQ, afterOpsQ)
	}

	// Metrics authentication and content checks.
	for _, authHdr := range []map[string]string{nil, {"Authorization": "Bearer wrong-token"}} {
		code, _, _ := httpDo("GET", "/metrics", nil, authHdr)
		if code != 401 && code != 403 {
			t.Fatalf("unauthorized metrics returned %d", code)
		}
	}
	bearer := map[string]string{"Authorization": "Bearer " + metricsToken}
	code, metricsBody, hdrs := httpDo("GET", "/metrics", nil, bearer)
	if code != 200 || hdrs.Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" || metricsBody == "" {
		t.Fatalf("bearer metrics failed: %d %s", code, metricsBody)
	}
	for _, name := range []string{
		"ds_panel_up", "ds_panel_ready", "ds_panel_restore_paused", "ds_panel_db_up",
		"ds_panel_pending_orders_count", "ds_panel_oldest_pending_order_age_seconds", "ds_panel_outbox_backlog_count",
		"ds_panel_upstream_pending_operations_count", "ds_panel_payment_suspense_count", "ds_panel_ledger_frozen",
		"ds_panel_last_backup_timestamp_seconds", "ds_panel_last_backup_age_seconds", "ds_panel_http_requests_total",
	} {
		if !strings.Contains(metricsBody, name) {
			t.Errorf("metrics missing %s", name)
		}
	}
	if !strings.Contains(metricsBody, "ds_panel_restore_paused 1") || !strings.Contains(metricsBody, "ds_panel_ready 0") || !strings.Contains(metricsBody, "ds_panel_db_up 1") {
		t.Fatal("paused metrics values incorrect")
	}
	for _, secret := range []string{
		h.pg.MigrationPassword, h.pg.RuntimePassword, pg2.MigrationPassword, pg2.RuntimePassword,
		h.pg.Migration, h.pg.Runtime, pg2.Migration, pg2.Runtime,
		targetData, h.store.Data, token, metricsToken, hex.EncodeToString(rootBytes),
	} {
		if secret != "" && strings.Contains(metricsBody, secret) {
			t.Fatalf("metrics leaked sensitive value %q", secret[:4])
		}
	}

	// Admin session cookie works; non-admin session gets 403.
	b2 := &browser{t: t, h: h2, email: b.email, password: b.password}
	b2.login()
	req := local("GET", "/metrics", "")
	req.AddCookie(b2.cookie)
	if w := call(h2, req); w.Code != 200 {
		t.Fatalf("admin session metrics failed: %d %s", w.Code, w.Body.String())
	}
	if _, err := pg2.DB.Exec("UPDATE ds_panel.user_roles SET role_id=(SELECT id FROM ds_panel.roles WHERE code='support')"); err != nil {
		t.Fatal(err)
	}
	nonAdmin := b2.another()
	nonAdmin.login()
	nreq := local("GET", "/metrics", "")
	nreq.AddCookie(nonAdmin.cookie)
	if w := call(h2, nreq); w.Code != 403 {
		t.Fatalf("non-admin session metrics returned %d", w.Code)
	}

	// Source site metrics include non-zero last-backup timestamp and age.
	srcMetricsHandler := New(Config{Gate: install.NewGate(h.store), Access: access})
	sreq := local("GET", "/metrics", "")
	sreq.Header.Set("Authorization", "Bearer "+metricsToken)
	smw := call(srcMetricsHandler, sreq)
	if smw.Code != 200 {
		t.Fatalf("source metrics failed: %d", smw.Code)
	}
	for _, line := range strings.Split(smw.Body.String(), "\n") {
		if strings.HasPrefix(line, "ds_panel_last_backup_timestamp_seconds ") {
			v, _ := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, "ds_panel_last_backup_timestamp_seconds ")), 64)
			if v <= 0 {
				t.Fatal("last backup timestamp is zero on source")
			}
		}
	}

	// Explicit resume with consistency verification, then external requests and queue drain resume.
	if err := backup.Resume(ctx, targetData, targetKey); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if code, body, _ := httpDo("GET", "/readyz", nil, nil); code != 200 || !strings.Contains(body, `"ready":true`) {
		t.Fatalf("readyz not ready after resume: %d %s", code, body)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var attempts int
		_ = pg2.DB.QueryRow("SELECT coalesce(max(attempts),0) FROM ds_panel.service_operations").Scan(&attempts)
		if restSrv.RequestCount() > 0 && attempts > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if restSrv.RequestCount() <= 0 {
		t.Fatal("resumed site did not deliver upstream request")
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var doneJobs int
		_ = pg2.DB.QueryRow("SELECT count(*) FROM ds_panel.jobs WHERE status='done'").Scan(&doneJobs)
		if doneJobs > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	var doneCount int
	if err := pg2.DB.QueryRow("SELECT count(*) FROM ds_panel.jobs WHERE status='done'").Scan(&doneCount); err != nil || doneCount == 0 {
		t.Fatalf("outbox did not resume after unpause: done=%d err=%v", doneCount, err)
	}
}

func TestReadyzUninstalledAndDatabaseUnavailable(t *testing.T) {
	access, _ := ParseAccess(origin, "")
	root := t.TempDir()
	emptyStore := install.Store{Data: filepath.Join(root, "empty"), KeyFile: filepath.Join(root, "k")}
	h := New(Config{Gate: install.NewGate(emptyStore), Access: access})
	req := local("GET", "/readyz", "")
	w := call(h, req)
	if w.Code != 503 || !strings.Contains(w.Body.String(), `"reason":"not_installed"`) || strings.Contains(w.Body.String(), root) {
		t.Fatalf("uninstalled readyz wrong: %d %s", w.Code, w.Body.String())
	}
	if hw := call(h, local("GET", "/healthz", "")); hw.Code != 200 || strings.TrimSpace(hw.Body.String()) != `{"ok":true}` {
		t.Fatal("healthz not minimal liveness")
	}

	// Installed site whose database disappears must report database_unavailable without leaking DSNs.
	hm := bmInstall(t, "demo", true)
	t.Setenv("METRICS_TOKEN", "tok-db-down-metrics")
	hm.pg.Close()
	hd := New(Config{Gate: install.NewGate(hm.store), Access: access})
	w = call(hd, local("GET", "/readyz", ""))
	if w.Code != 503 || !strings.Contains(w.Body.String(), `"database_unavailable"`) || strings.Contains(w.Body.String(), hm.pg.MigrationPassword) {
		t.Fatalf("db down readyz wrong: %d %s", w.Code, w.Body.String())
	}
	mr := local("GET", "/metrics", "")
	mr.Header.Set("Authorization", "Bearer tok-db-down-metrics")
	mw := call(hd, mr)
	if mw.Code != 200 || !strings.Contains(mw.Body.String(), "ds_panel_db_up 0") || !strings.Contains(mw.Body.String(), "ds_panel_ready 0") {
		t.Fatalf("db down metrics wrong: %d %s", mw.Code, mw.Body.String())
	}
}
