package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ds-panel/internal/domains"
	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
	"ds-panel/internal/upgrade"
)

func TestUpgradeEndpointsRBACValidationCSRFAndAudit(t *testing.T) {
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	c := config(t)
	access, err := ParseAccess(origin, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Access = access
	credDir := t.TempDir()
	writeCred := func(name, value string) string {
		p := filepath.Join(credDir, name)
		if err := os.WriteFile(p, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c.Database = install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: writeCred("mig", pg.MigrationPassword), RuntimePasswordFile: writeCred("run", pg.RuntimePassword),
		Schema: "ds_panel",
	}
	c.Domains = domains.NewManager(domains.Config{TLSMode: "off"})

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sess, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	f := install.Flow{Gate: c.Gate, Bundled: c.Database, Origin: origin}
	ref, err := f.CheckDatabase(t.Context(), sess, csrf, install.DatabaseInput{Kind: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, email: "owner@example.invalid", password: rand.Text() + "#a8B"}
	f.Domains = acmetest.NewInstallManager(t)
	if _, err := f.BindDomain(t.Context(), sess, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	review, err := f.Prepare(t.Context(), sess, csrf, ref, install.SiteInput{
		Settings: install.Settings{Domain: acmetest.Host, Name: "UpgradeRBAC", Mode: "demo", Currency: "CNY", Origin: origin, Timezone: "UTC"},
		Email:    b.email, Password: b.password, Confirm: b.password,
	})
	if err != nil || f.Submit(t.Context(), sess, csrf, review.RequestID) != nil {
		t.Fatalf("fixture install failed: %v", err)
	}

	store := c.Gate.Store
	upgMgr := upgrade.NewManager(upgrade.Config{
		DataDir: store.Data, KeyFile: store.KeyFile,
		CurrentVersion: "v0.1.0", DefaultEnabled: false,
		DefaultSourceURL:   "https://example.invalid/releases",
		DefaultChannel:     upgrade.ChannelStable,
		BuiltinPublicKey:   base64.StdEncoding.EncodeToString(pub),
		DeployModeOverride: upgrade.DeployModeStandalone,
	})
	c.Upgrade = upgMgr
	h := New(c)
	b.h = h
	b.login()

	// Owner can read overview and page, even when check disabled.
	ov := b.doMethod("GET", "admin/upgrade", nil, http.StatusOK)
	if ov["current"].(data)["version"] != "v0.1.0" {
		t.Fatalf("unexpected current build info in response: %+v", ov["current"])
	}
	pageW := call(h, upgradeTestPageReq(b, "GET", "/admin/upgrade"))
	if pageW.Code != http.StatusOK {
		t.Fatalf("expected /admin/upgrade page 200 for owner, got %d", pageW.Code)
	}

	// Check disabled -> conflict error code.
	chk := b.sendMethod("POST", "admin/upgrade/check", data{})
	if chk.Code != http.StatusConflict {
		t.Fatalf("disabled check expected 409, got %d %s", chk.Code, chk.Body.String())
	}

	// Non-HTTPS loopback and private IP sources rejected by SSRF validation.
	badSet := b.sendMethod("PUT", "admin/upgrade/settings", data{
		"enabled": false, "sourceUrl": "http://127.0.0.1:9999/releases", "channel": "stable", "extraPublicKeys": []string{},
	})
	if badSet.Code != http.StatusUnprocessableEntity {
		t.Fatalf("loopback http source must be rejected, got %d %s", badSet.Code, badSet.Body.String())
	}
	privSet := b.sendMethod("PUT", "admin/upgrade/settings", data{
		"enabled": true, "sourceUrl": "https://192.168.1.5/releases", "channel": "stable", "extraPublicKeys": []string{},
	})
	if privSet.Code != http.StatusUnprocessableEntity {
		t.Fatalf("private IP source must be rejected, got %d", privSet.Code)
	}

	// Valid settings update persists and writes audit_logs.
	saved := b.doMethod("PUT", "admin/upgrade/settings", data{
		"enabled": false, "sourceUrl": "https://example.invalid/releases", "channel": "prerelease", "extraPublicKeys": []string{base64.StdEncoding.EncodeToString(pub)},
	}, http.StatusOK)
	if saved["settings"].(data)["channel"] != "prerelease" {
		t.Fatalf("unexpected saved settings: %+v", saved)
	}

	// Apply blocked without backup key -> mapped 422, no helper started.
	applyBlocked := b.sendMethod("POST", "admin/upgrade/apply", data{"version": "v0.2.0"})
	if applyBlocked.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 backup_key_required, got %d %s", applyBlocked.Code, applyBlocked.Body.String())
	}
	var errObj map[string]any
	_ = json.Unmarshal(applyBlocked.Body.Bytes(), &errObj)
	if errObj["error"] != "backup_key_required" {
		t.Fatalf("expected backup_key_required error code, got %v", errObj)
	}

	// CSRF check: valid session cookie without X-CSRF-Token is rejected.
	noCSRF := local("POST", "/api/v1/admin/upgrade/check", "{}")
	noCSRF.Header.Set("Content-Type", "application/json")
	noCSRF.AddCookie(b.cookie)
	if w := call(h, noCSRF); w.Code != http.StatusForbidden {
		t.Fatalf("expected CSRF rejection 403, got %d", w.Code)
	}

	// Unauthenticated request rejected.
	anon := call(h, local("GET", "/api/v1/admin/upgrade", ""))
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthenticated 401, got %d", anon.Code)
	}

	// Demote owner to plain user role: every upgrade endpoint and page must be forbidden.
	var ownerID string
	if err := pg.DB.QueryRow(`SELECT u.id::text FROM ds_panel.users u JOIN ds_panel.user_roles ur ON ur.user_id=u.id JOIN ds_panel.roles r ON r.id=ur.role_id WHERE r.code='owner' LIMIT 1`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	execRole := func(role string) {
		if _, err := pg.DB.Exec(`UPDATE ds_panel.user_roles SET role_id=(SELECT id FROM ds_panel.roles WHERE code=$1) WHERE user_id=$2::uuid`, role, ownerID); err != nil {
			t.Fatal(err)
		}
	}
	defer execRole("owner")

	execRole("user")
	for _, req := range []*http.Request{
		upgradeTestReq(b, http.MethodGet, "admin/upgrade", nil),
		upgradeTestReq(b, http.MethodGet, "admin/upgrade/status", nil),
		upgradeTestReq(b, http.MethodPost, "admin/upgrade/check", data{}),
		upgradeTestReq(b, http.MethodPut, "admin/upgrade/settings", data{"enabled": false, "sourceUrl": "https://example.invalid/releases", "channel": "stable"}),
		upgradeTestReq(b, http.MethodPost, "admin/upgrade/apply", data{"version": "v0.2.0"}),
		upgradeTestReq(b, http.MethodPost, "admin/upgrade/rollback", data{}),
	} {
		if w := call(h, req); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s expected 403 for non-admin, got %d: %s", req.Method, req.URL.Path, w.Code, w.Body.String())
		}
	}
	if w := call(h, upgradeTestPageReq(b, "GET", "/admin/upgrade")); w.Code != http.StatusForbidden {
		t.Fatalf("/admin/upgrade page expected 403 for non-admin, got %d", w.Code)
	}

	// Admin role (non-owner) also has site.manage and can read.
	execRole("admin")
	b.doMethod("GET", "admin/upgrade", nil, http.StatusOK)
	execRole("owner")

	// Audit records for settings update and denials exist.
	var okAudit, denyAudit int
	if err := pg.DB.QueryRow(`SELECT count(*) FROM ds_panel.audit_logs WHERE action='upgrade.settings_update' AND outcome='success'`).Scan(&okAudit); err != nil || okAudit == 0 {
		t.Fatalf("expected upgrade.settings_update success audit, got %d err=%v", okAudit, err)
	}
	if err := pg.DB.QueryRow(`SELECT count(*) FROM ds_panel.audit_logs WHERE action LIKE 'upgrade.%' AND outcome='denied'`).Scan(&denyAudit); err != nil || denyAudit == 0 {
		t.Fatalf("expected denied upgrade audit entries, got %d err=%v", denyAudit, err)
	}
}

func upgradeTestReq(b *browser, method, path string, in any) *http.Request {
	raw := ""
	if in != nil {
		v, _ := json.Marshal(in)
		raw = string(v)
	}
	r := local(method, "/api/v1/"+path, raw)
	if raw != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.AddCookie(b.cookie)
	r.Header.Set("X-CSRF-Token", b.csrf)
	return r
}

func upgradeTestPageReq(b *browser, method, path string) *http.Request {
	r := local(method, path, "")
	r.AddCookie(b.cookie)
	return r
}
