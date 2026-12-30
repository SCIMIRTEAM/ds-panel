package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/domains"
	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
	"golang.org/x/crypto/acme"
)

type stubResolver struct {
	records map[string][]net.IPAddr
}

func (r *stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	ips, ok := r.records[host]
	if !ok {
		return nil, errors.New("nxdomain")
	}
	return ips, nil
}

type stubPublicIP struct {
	ips []string
}

func (p stubPublicIP) PublicIPs(_ context.Context) ([]string, error) {
	return p.ips, nil
}

func (b *browser) sendMethod(method, path string, in any) *httptest.ResponseRecorder {
	b.t.Helper()
	raw := ""
	if in != nil {
		v, _ := json.Marshal(in)
		raw = string(v)
	}
	r := local(method, "/api/v1/"+path, raw)
	if raw != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	r.Header.Set("X-CSRF-Token", b.csrf)
	return call(b.h, r)
}

func (b *browser) doMethod(method, path string, in any, want int) data {
	b.t.Helper()
	w := b.sendMethod(method, path, in)
	if w.Code != want {
		b.t.Fatalf("%s %s expected %d, got %d: %s", method, path, want, w.Code, w.Body.String())
	}
	var obj data
	if w.Code != 204 && json.Unmarshal(w.Body.Bytes(), &obj) != nil {
		b.t.Fatalf("%s %s invalid JSON: %s", method, path, w.Body.String())
	}
	return obj
}

func setupDomainSite(t *testing.T, tlsMode string, resolver domains.Resolver, ca *acmetest.Server) (*browser, *sql.DB, *domains.Manager, http.Handler) {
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

	private := func(value string) string {
		path := filepath.Join(t.TempDir(), "credential")
		if os.WriteFile(path, []byte(value), 0600) != nil {
			t.Fatal("fixture")
		}
		return path
	}

	c := config(t)
	if tlsMode == "auto" {
		acc, err := ParseAccessWithMode(origin, "", true)
		if err != nil {
			t.Fatal(err)
		}
		c.Access = acc
	}
	c.Database = install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: private(pg.MigrationPassword), RuntimePasswordFile: private(pg.RuntimePassword),
	}

	domCfg := domains.Config{
		TLSMode:               tlsMode,
		HTTPListen:            ":80",
		HTTPSListen:           ":443",
		Resolver:              resolver,
		PublicIPProvider:      stubPublicIP{ips: []string{"203.0.113.10"}},
		DisableExternalLookup: true,
	}
	if ca != nil {
		domCfg.ACMEDirectory = ca.DirectoryURL()
		domCfg.ACMEHTTPClient = ca.Client()
	}
	mgr := domains.NewManager(domCfg)
	c.Domains = mgr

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
		Settings: install.Settings{Domain: acmetest.Host, Name: "DomainTest", Mode: "demo", Currency: "CNY", Origin: origin, Timezone: "UTC"},
		Email:    b.email, Password: b.password, Confirm: b.password,
	})
	if err != nil || f.Submit(t.Context(), s, csrf, review.RequestID) != nil {
		t.Fatalf("fixture install failed: %v", err)
	}

	// Exercise administration on an existing installation with an empty domain list.
	if _, err := pg.DB.Exec("DELETE FROM ds_panel.site_domains"); err != nil {
		t.Fatal(err)
	}
	h := New(c)
	b.h = h
	b.login()
	b.fresh()
	b.do("admin/registration", data{"enabled": true}, 200)
	return b, pg.DB, mgr, h
}

func TestDomainsRBACCRUDCertsACMEAuditAndRedirects(t *testing.T) {
	ca, err := acmetest.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()

	res := &stubResolver{
		records: map[string][]net.IPAddr{
			"panel.example.com":       {{IP: net.ParseIP("203.0.113.10")}},
			"secondary.example.com":   {{IP: net.ParseIP("198.51.100.77")}},
			"alpn.example.com":        {{IP: net.ParseIP("203.0.113.10")}},
			"xn--fiq228c.example.com": {{IP: net.ParseIP("203.0.113.10")}},
		},
	}

	owner, db, mgr, h := setupDomainSite(t, "auto", res, ca)
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	ctx := t.Context()

	// Wire ACME HTTP-01 challenge validator through the FULL httpapi handler (external IP, no Origin!).
	ca.ValidateHTTP01 = func(host, token, expectedKeyAuth string) error {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/.well-known/acme-challenge/"+token, nil)
		req.RemoteAddr = "198.51.100.55:44321"
		w := call(h, req)
		if w.Code != http.StatusOK {
			return errors.New("HTTP-01 challenge did not return 200 through httpapi handler")
		}
		if w.Body.String() != expectedKeyAuth {
			return errors.New("HTTP-01 challenge body mismatch")
		}
		return nil
	}
	ca.ValidateTLSALPN01 = func(host string, expectedDigest [32]byte) error {
		cert, err := mgr.GetCertificate(&tls.ClientHelloInfo{
			ServerName:      host,
			SupportedProtos: []string{acme.ALPNProto},
		})
		if err != nil {
			return err
		}
		return acmetest.VerifyALPNChallengeCert(cert, host, expectedDigest)
	}

	// 1. RBAC matrix: user, support, finance, operations DENIED 403; admin & owner ALLOWED.
	regularUser := owner.member("regular-dom")
	supportUser := owner.member("support-dom")
	financeUser := owner.member("finance-dom")
	opsUser := owner.member("ops-dom")
	adminUser := owner.member("admin-dom")

	owner.do("admin/users/roles", data{"id": supportUser.id, "roles": []string{"support"}}, 200)
	owner.do("admin/users/roles", data{"id": financeUser.id, "roles": []string{"finance"}}, 200)
	owner.do("admin/users/roles", data{"id": opsUser.id, "roles": []string{"operations"}}, 200)
	owner.do("admin/users/roles", data{"id": adminUser.id, "roles": []string{"admin"}}, 200)

	supportUser = supportUser.another()
	supportUser.login()
	financeUser = financeUser.another()
	financeUser.login()
	opsUser = opsUser.another()
	opsUser.login()
	adminUser = adminUser.another()
	adminUser.login()

	for name, actor := range map[string]*browser{
		"user":       regularUser,
		"support":    supportUser,
		"finance":    financeUser,
		"operations": opsUser,
	} {
		actor.doMethod("GET", "admin/domains", nil, 403)
		actor.doMethod("POST", "admin/domains", data{"host": "denied-" + name + ".example.com"}, 403)
		actor.doMethod("PUT", "admin/domains/settings", data{
			"acmeEmail": "x@example.com", "acmeStaging": false, "forceHttps": true,
			"redirectToPrimary": false, "hstsEnabled": false, "hstsMaxAge": 31536000,
		}, 403)
		pageReq := local("GET", "/admin/domains", "")
		pageReq.AddCookie(actor.cookie)
		if call(h, pageReq).Code != 403 {
			t.Fatalf("role %s should not access /admin/domains page", name)
		}
	}

	// Unauthenticated denied 401
	anonReq := local("GET", "/api/v1/admin/domains", "")
	if call(h, anonReq).Code != 401 {
		t.Fatal("unauthenticated GET /api/v1/admin/domains should return 401")
	}

	// Admin CAN list and manage domains
	initial := adminUser.doMethod("GET", "admin/domains", nil, 200)
	if len(initial["domains"].([]any)) != 0 {
		t.Fatalf("expected 0 initial domains, got %v", initial["domains"])
	}
	rt := initial["runtime"].(data)
	if rt["tlsMode"] != "auto" || rt["httpListen"] != ":80" || rt["httpsListen"] != ":443" {
		t.Fatalf("unexpected runtime info: %+v", rt)
	}
	pubIPs := rt["publicIps"].([]any)
	if len(pubIPs) != 1 || pubIPs[0] != "203.0.113.10" {
		t.Fatalf("unexpected publicIps: %+v", pubIPs)
	}
	// Admin page /admin/domains accessible for admin
	adminPageReq := local("GET", "/admin/domains", "")
	adminPageReq.AddCookie(adminUser.cookie)
	if call(h, adminPageReq).Code != 200 {
		t.Fatal("admin should access /admin/domains")
	}

	// 2. CRUD + IDN + primary switching
	adminUser.doMethod("POST", "admin/domains", data{"host": "https://bad.example.com"}, 422)
	adminUser.doMethod("POST", "admin/domains", data{"host": "127.0.0.1"}, 422)

	d1 := adminUser.doMethod("POST", "admin/domains", data{"host": "Panel.Example.COM", "setPrimary": true}, 201)["domain"].(data)
	d1ID := d1["id"].(string)
	if d1["host"] != "panel.example.com" || d1["displayHost"] != "panel.example.com" || d1["isPrimary"] != true {
		t.Fatalf("unexpected domain 1: %+v", d1)
	}
	// Duplicate host -> 409
	adminUser.doMethod("POST", "admin/domains", data{"host": "panel.example.com"}, 409)

	d2 := owner.doMethod("POST", "admin/domains", data{"host": "secondary.example.com"}, 201)["domain"].(data)
	d2ID := d2["id"].(string)
	d3 := owner.doMethod("POST", "admin/domains", data{"host": "alpn.example.com"}, 201)["domain"].(data)
	d3ID := d3["id"].(string)
	dIDN := owner.doMethod("POST", "admin/domains", data{"host": "中文.example.com"}, 201)["domain"].(data)
	dIDNID := dIDN["id"].(string)
	if dIDN["host"] != "xn--fiq228c.example.com" || dIDN["displayHost"] != "中文.example.com" {
		t.Fatalf("unexpected IDN domain: %+v", dIDN)
	}

	// Switch primary to d2, then back to d1
	p2 := owner.doMethod("POST", "admin/domains/"+d2ID+"/primary", nil, 200)["domain"].(data)
	if p2["isPrimary"] != true {
		t.Fatal("d2 did not become primary")
	}
	p1 := owner.doMethod("POST", "admin/domains/"+d1ID+"/primary", nil, 200)["domain"].(data)
	if p1["isPrimary"] != true {
		t.Fatal("d1 did not become primary")
	}

	// 3. DNS checks: ok, mismatch, error
	chk1 := owner.doMethod("POST", "admin/domains/"+d1ID+"/check-dns", nil, 200)["domain"].(data)
	if chk1["dnsStatus"] != "ok" || chk1["dnsCheckedAt"] == nil {
		t.Fatalf("expected dnsStatus=ok for d1, got %+v", chk1)
	}
	chk2 := owner.doMethod("POST", "admin/domains/"+d2ID+"/check-dns", nil, 200)["domain"].(data)
	if chk2["dnsStatus"] != "mismatch" || chk2["dnsError"] == "" {
		t.Fatalf("expected dnsStatus=mismatch for d2, got %+v", chk2)
	}
	owner.doMethod("POST", "admin/domains/"+d3ID+"/check-dns", nil, 200)

	// 4. ACME mock issuance: refused for DNS mismatch, succeeds for DNS ok (HTTP-01 & TLS-ALPN-01)
	owner.doMethod("POST", "admin/domains/"+d2ID+"/issue-cert", nil, 422)
	if ca.IssuedCount.Load() != 0 {
		t.Fatal("ACME should not be called when DNS is mismatch")
	}

	ca.ChallengeTypes = []string{"http-01"}
	issued1 := owner.doMethod("POST", "admin/domains/"+d1ID+"/issue-cert", nil, 200)["domain"].(data)
	if issued1["certStatus"] != "valid" || issued1["certSource"] != "acme" || issued1["certIssuer"] != "DS-Panel Test ACME CA" {
		t.Fatalf("unexpected ACME HTTP-01 issued domain: %+v", issued1)
	}
	if ca.HTTP01Count.Load() != 1 {
		t.Fatalf("expected 1 HTTP-01 validation through httpapi handler, got %d", ca.HTTP01Count.Load())
	}

	ca.ChallengeTypes = []string{"tls-alpn-01"}
	issued3 := owner.doMethod("POST", "admin/domains/"+d3ID+"/issue-cert", nil, 200)["domain"].(data)
	if issued3["certStatus"] != "valid" || ca.TLSALPN01Count.Load() != 1 {
		t.Fatalf("unexpected ACME TLS-ALPN-01 issued domain: %+v", issued3)
	}

	// 5. Custom certificate upload + validation + Vault encryption
	now := time.Now().UTC()
	validCert, validKey, _, err := acmetest.SelfSignedCert([]string{"secondary.example.com"}, now.Add(-time.Hour), now.Add(72*time.Hour), "Uploaded Corp CA")
	if err != nil {
		t.Fatal(err)
	}
	wrongHostCert, wrongHostKey, _, err := acmetest.SelfSignedCert([]string{"wrong.example.com"}, now.Add(-time.Hour), now.Add(72*time.Hour), "Wrong CA")
	if err != nil {
		t.Fatal(err)
	}
	expCert, expKey, _, err := acmetest.SelfSignedCert([]string{"secondary.example.com"}, now.Add(-48*time.Hour), now.Add(-time.Hour), "Expired CA")
	if err != nil {
		t.Fatal(err)
	}

	owner.doMethod("POST", "admin/domains/"+d2ID+"/upload-cert", data{"certPem": wrongHostCert, "keyPem": wrongHostKey}, 422)
	owner.doMethod("POST", "admin/domains/"+d2ID+"/upload-cert", data{"certPem": expCert, "keyPem": expKey}, 422)
	owner.doMethod("POST", "admin/domains/"+d2ID+"/upload-cert", data{"certPem": validCert, "keyPem": wrongHostKey}, 422)

	up2 := owner.doMethod("POST", "admin/domains/"+d2ID+"/upload-cert", data{"certPem": validCert, "keyPem": validKey}, 200)["domain"].(data)
	if up2["certSource"] != "custom" || up2["certStatus"] != "valid" || up2["certIssuer"] != "Uploaded Corp CA" {
		t.Fatalf("unexpected custom cert upload response: %+v", up2)
	}
	served2, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "secondary.example.com"})
	if err != nil || served2 == nil {
		t.Fatalf("uploaded custom cert not served by GetCertificate: %v", err)
	}
	leaf2, err := x509.ParseCertificate(served2.Certificate[0])
	if err != nil || leaf2.Issuer.CommonName != "Uploaded Corp CA" {
		t.Fatalf("unexpected served custom cert: %v", err)
	}

	// 6. Settings update (enable ForceHTTPS, RedirectToPrimary, HSTS)
	owner.doMethod("PUT", "admin/domains/settings", data{
		"acmeEmail": "not-an-email", "acmeStaging": false, "forceHttps": true,
		"redirectToPrimary": true, "hstsEnabled": true, "hstsMaxAge": 31536000,
	}, 422)
	owner.doMethod("PUT", "admin/domains/settings", data{
		"acmeEmail": "ops@example.com", "acmeStaging": false, "forceHttps": true,
		"redirectToPrimary": true, "hstsEnabled": true, "hstsMaxAge": -1,
	}, 422)
	updSettings := owner.doMethod("PUT", "admin/domains/settings", data{
		"acmeEmail": "Ops@Example.COM", "acmeStaging": false, "forceHttps": true,
		"redirectToPrimary": true, "hstsEnabled": true, "hstsMaxAge": 31536000,
	}, 200)["settings"].(data)
	if updSettings["acmeEmail"] != "ops@example.com" || updSettings["redirectToPrimary"] != true || updSettings["hstsEnabled"] != true {
		t.Fatalf("unexpected updated settings: %+v", updSettings)
	}

	// 7. Host whitelist, HTTP -> HTTPS redirect, non-primary -> primary 301 redirect, HSTS header, CSRF Origin
	// 7a. Unbound host -> 403 untrusted_origin
	evilReq := httptest.NewRequest("GET", "https://evil.example.com/login", nil)
	evilReq.RemoteAddr = "198.51.100.88:55555"
	if w := call(h, evilReq); w.Code != 403 {
		t.Fatalf("unbound host should be rejected 403, got %d", w.Code)
	}

	// 7b. Bound domain over HTTP with ForceHTTPS=true -> 301/308 redirect to https://<host><uri>
	httpGet := httptest.NewRequest("GET", "http://panel.example.com/login", nil)
	httpGet.RemoteAddr = "198.51.100.88:55555"
	wHTTP := call(h, httpGet)
	if wHTTP.Code != http.StatusMovedPermanently || wHTTP.Header().Get("Location") != "https://panel.example.com/login" {
		t.Fatalf("expected 301 to https://panel.example.com/login, got %d %q", wHTTP.Code, wHTTP.Header().Get("Location"))
	}
	httpPost := httptest.NewRequest("POST", "http://panel.example.com/api/v1/auth/login", nil)
	httpPost.RemoteAddr = "198.51.100.88:55555"
	if w := call(h, httpPost); w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "https://panel.example.com/api/v1/auth/login" {
		t.Fatalf("expected 308 for HTTP POST, got %d %q", w.Code, w.Header().Get("Location"))
	}
	// /healthz is never redirected
	healthReq := httptest.NewRequest("GET", "http://panel.example.com/healthz", nil)
	healthReq.RemoteAddr = "127.0.0.1:4242"
	if w := call(h, healthReq); w.Code != 200 {
		t.Fatalf("/healthz should return 200 without redirect, got %d", w.Code)
	}

	// 7c. Non-primary bound domain over HTTPS -> 301 redirect to primary + HSTS header
	secHTTPS := httptest.NewRequest("GET", "https://secondary.example.com/shop", nil)
	secHTTPS.RemoteAddr = "198.51.100.88:55555"
	wSec := call(h, secHTTPS)
	if wSec.Code != http.StatusMovedPermanently || wSec.Header().Get("Location") != "https://panel.example.com/shop" {
		t.Fatalf("expected 301 to primary https://panel.example.com/shop, got %d %q", wSec.Code, wSec.Header().Get("Location"))
	}
	if wSec.Header().Get("Strict-Transport-Security") != "max-age=31536000" {
		t.Fatalf("expected HSTS header on HTTPS redirect, got %q", wSec.Header().Get("Strict-Transport-Security"))
	}

	// 7d. Primary bound domain over HTTPS -> allowed, HSTS set, Origin CSRF enforced, Secure cookie set
	priHTTPS := httptest.NewRequest("GET", "https://panel.example.com/api/v1/auth/session", nil)
	priHTTPS.RemoteAddr = "198.51.100.88:55555"
	wPri := call(h, priHTTPS)
	if wPri.Code != 200 {
		t.Fatalf("primary bound domain HTTPS request failed: %d %s", wPri.Code, wPri.Body.String())
	}
	if wPri.Header().Get("Strict-Transport-Security") != "max-age=31536000" {
		t.Fatalf("missing HSTS header on HTTPS response: %q", wPri.Header().Get("Strict-Transport-Security"))
	}
	cookies := wPri.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].Secure {
		t.Fatalf("expected Secure session cookie over TLS: %+v", cookies)
	}

	// Mutating request on bound domain with matching https://<bound-domain> Origin succeeds!
	mutOK := httptest.NewRequest("POST", "https://panel.example.com/api/v1/me/profile", strings.NewReader(`{"name":"Owner"}`))
	mutOK.RemoteAddr = "198.51.100.88:55555"
	mutOK.Header.Set("Origin", "https://panel.example.com")
	mutOK.Header.Set("Content-Type", "application/json")
	mutOK.Header.Set("X-CSRF-Token", owner.csrf)
	mutOK.AddCookie(owner.cookie)
	if w := call(h, mutOK); w.Code != 200 {
		t.Fatalf("bound domain mutating request with matching Origin failed: %d %s", w.Code, w.Body.String())
	}
	// Mutating request on bound domain with mismatched Origin rejected 403!
	mutBadOrigin := httptest.NewRequest("POST", "https://panel.example.com/api/v1/me/profile", strings.NewReader(`{"name":"Evil"}`))
	mutBadOrigin.RemoteAddr = "198.51.100.88:55555"
	mutBadOrigin.Header.Set("Origin", "https://evil.example.com")
	mutBadOrigin.Header.Set("Content-Type", "application/json")
	mutBadOrigin.Header.Set("X-CSRF-Token", owner.csrf)
	mutBadOrigin.AddCookie(owner.cookie)
	if w := call(h, mutBadOrigin); w.Code != 403 {
		t.Fatalf("expected 403 for mismatched Origin on bound domain, got %d", w.Code)
	}

	// 8. Delete domain & confirm cert + host immediately revoked from cache/whitelist
	owner.doMethod("DELETE", "admin/domains/"+dIDNID, nil, 200)
	delReq := httptest.NewRequest("GET", "https://xn--fiq228c.example.com/login", nil)
	delReq.RemoteAddr = "198.51.100.88:55555"
	if w := call(h, delReq); w.Code != 403 {
		t.Fatalf("deleted domain should be rejected 403, got %d", w.Code)
	}

	// 9. Verify audit_logs contains all 7 domain actions AND zero private key material!
	var auditDump string
	if err := db.QueryRowContext(ctx, `SELECT json_agg(a)::text FROM audit_logs a`).Scan(&auditDump); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(auditDump, "PRIVATE KEY") || strings.Contains(auditDump, validKey) {
		t.Fatal("LEAK: private key material appeared in audit_logs")
	}
	for _, action := range []string{
		"domain.create",
		"domain.delete",
		"domain.set_primary",
		"domain.dns_check",
		"domain.cert_issue",
		"domain.cert_upload",
		"domain.settings_update",
	} {
		var cnt int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_logs WHERE action=$1 AND outcome='success'`, action).Scan(&cnt); err != nil {
			t.Fatal(err)
		}
		if cnt < 1 {
			t.Fatalf("expected >= 1 success audit_logs entry for %q, got %d", action, cnt)
		}
	}
}

func TestInstallWizardRequiredDomainAndAutoTLSInstallAccess(t *testing.T) {
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	private := func(value string) string {
		path := filepath.Join(t.TempDir(), "private")
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	c := config(t)
	acc, err := ParseAccessWithMode(origin, "", true)
	if err != nil {
		t.Fatal(err)
	}
	c.Access = acc
	c.Database = install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: private(pg.MigrationPassword), RuntimePasswordFile: private(pg.RuntimePassword),
	}
	ca, err := acmetest.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()
	records := &stubResolver{records: map[string][]net.IPAddr{
		"wizard.example.com": {{IP: net.ParseIP(acmetest.IP)}},
		"wrong.example.com":  {{IP: net.ParseIP(acmetest.IP)}, {IP: net.ParseIP("2001:db8::5")}},
	}}
	mgr := domains.NewManager(domains.Config{
		TLSMode: "auto", Resolver: records, PublicIPs: []string{acmetest.IP}, ACMEDirectory: ca.DirectoryURL(),
		HTTPListen:            ":8080",
		HTTPSListen:           ":8443",
		DisableExternalLookup: true,
	})
	c.Domains = mgr

	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	h := New(c)

	// During install phase in auto-TLS mode, direct IP access on configured HTTP port is allowed!
	directIPReq := httptest.NewRequest("GET", "http://203.0.113.10:8080/install", nil)
	directIPReq.RemoteAddr = "198.51.100.12:55123"
	if w := call(h, directIPReq); w.Code != 200 {
		t.Fatalf("expected direct IP install access in auto mode, got %d", w.Code)
	}

	cookie := &http.Cookie{Name: cookieName, Value: token}
	post := func(path string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := local("POST", path, string(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(cookie)
		w := call(h, r)
		if w.Code != want {
			t.Fatalf("%s expected %d, got %d: %s", path, want, w.Code, w.Body.String())
		}
		return w
	}

	dbRes := post(prefix+"database", map[string]string{"kind": "bundled"}, 200)
	var dbObj data
	_ = json.Unmarshal(dbRes.Body.Bytes(), &dbObj)
	dbID := dbObj["databaseId"].(string)

	password := rand.Text() + "!1Az"
	email := "admin@example.invalid"

	bind := func(host string, status int) {
		post(prefix+"domain", data{"databaseId": dbID, "domain": host}, status)
	}
	site := data{"databaseId": dbID, "name": "WizardSite", "email": email, "password": password, "confirm": password, "mode": "demo", "currency": "CNY", "timezone": "UTC", "origin": origin}
	post(prefix+"site", site, 422)
	site["domain"] = "wizard.example.com"
	post(prefix+"site", site, 422)
	for _, host := range []string{"", "localhost", "missing.example.com", "wrong.example.com"} {
		bind(host, 422)
	}
	if ca.HTTP01Count.Load() != 0 || ca.IssuedCount.Load() != 0 {
		t.Fatal("issued before DNS validation")
	}
	ca.ValidateHTTP01 = func(host, token, want string) error {
		w := call(h, httptest.NewRequest("GET", "http://"+host+domains.ACMEChallengePrefix+token, nil))
		if w.Code != 200 || w.Body.String() != want {
			return errors.New("challenge failed")
		}
		return nil
	}
	ca.FailFinalize = true
	bind("wizard.example.com", 422)
	post(prefix+"site", site, 422)
	if c.Gate.Store.Installed() {
		t.Fatal("installed without certificate")
	}
	ca.FailFinalize = false
	bind("wizard.example.com", 200)
	bind("wizard.example.com", 200)
	if ca.IssuedCount.Load() != 1 {
		t.Fatal("retry duplicated certificate")
	}
	site["domain"] = "different.example.com"
	post(prefix+"site", site, 422)
	siteRes := post(prefix+"site", map[string]string{
		"databaseId": dbID, "name": "WizardSite", "email": email, "password": password, "confirm": password,
		"mode": "demo", "currency": "CNY", "timezone": "UTC", "origin": origin, "domain": "  Wizard.Example.COM  ",
	}, 200)
	var reviewObj data
	_ = json.Unmarshal(siteRes.Body.Bytes(), &reviewObj)
	settingsObj := reviewObj["settings"].(data)
	if settingsObj["domain"] != "wizard.example.com" {
		t.Fatalf("expected review settings.domain='wizard.example.com', got %+v", settingsObj)
	}

	// Submit install -> inserts wizard.example.com as primary domain & refreshes snapshot!
	result := post(prefix+"submit", map[string]string{"requestId": reviewObj["requestId"].(string)}, 201)
	if !strings.Contains(result.Body.String(), "https://wizard.example.com:8443/login") {
		t.Fatal("bad redirect")
	}
	// Restart without the pending in-memory certificate or migration credentials.
	c.Domains = domains.NewManager(domains.Config{TLSMode: "auto", HTTPListen: ":8080", HTTPSListen: ":8443", DisableExternalLookup: true})
	c.Database = install.Database{}
	restarted := New(c)
	if _, err := c.Domains.GetCertificate(&tls.ClientHelloInfo{ServerName: "wizard.example.com"}); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest("GET", "https://wizard.example.com:8443/login", nil)
	login.TLS.ServerName = "wizard.example.com"
	login.Header.Set("Sec-Fetch-Mode", "navigate")
	login.Header.Set("Sec-Fetch-Dest", "document")
	login.Header.Set("Sec-Fetch-Site", "cross-site")
	if w := call(restarted, login); w.Code != 200 {
		t.Fatalf("login navigation: %d", w.Code)
	}

	var host, displayHost string
	var isPrimary bool
	if err := pg.DB.QueryRow(`SELECT host,display_host,is_primary FROM ds_panel.site_domains`).Scan(&host, &displayHost, &isPrimary); err != nil {
		t.Fatalf("expected initial domain in site_domains: %v", err)
	}
	if host != "wizard.example.com" || displayHost != "wizard.example.com" || !isPrimary {
		t.Fatalf("unexpected initial domain row: %q %q primary=%v", host, displayHost, isPrimary)
	}

	// Snapshot immediately knows wizard.example.com (without waiting for background worker)
	snap := mgr.Snapshot()
	if snap.PrimaryHost != "wizard.example.com" || !snap.Domains[snap.PrimaryHost].HasCert || snap.Domains[snap.PrimaryHost].DNSStatus != "ok" {
		t.Fatalf("snapshot did not refresh after install submit: %+v", snap)
	}

	// After install completes, direct IP access is NO LONGER allowed!
	postInstallIP := httptest.NewRequest("GET", "http://203.0.113.10:8080/login", nil)
	postInstallIP.RemoteAddr = "198.51.100.12:55123"
	if w := call(h, postInstallIP); w.Code != 403 {
		t.Fatalf("direct IP should be rejected 403 after install completes, got %d", w.Code)
	}
}

// Simulates an upgraded v0.1.1 native install switched from 8080/TLS=off to :80/:443
// with DS_ORIGIN omitted (server defaults origin to http://127.0.0.1:80).
func TestUpgradedLegacyWizardPort80PublicHTTPFlow(t *testing.T) {
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	private := func(value string) string {
		path := filepath.Join(t.TempDir(), "private")
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	const defaultLoopbackOrigin = "http://127.0.0.1:80"
	const publicIPOrigin = "http://203.0.113.10"

	c := config(t)
	acc, err := ParseAccessWithMode(defaultLoopbackOrigin, "", true)
	if err != nil {
		t.Fatal(err)
	}
	c.Access = acc
	c.Database = install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: private(pg.MigrationPassword), RuntimePasswordFile: private(pg.RuntimePassword),
	}
	ca, err := acmetest.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()
	records := &stubResolver{records: map[string][]net.IPAddr{
		"upgraded.example.com": {{IP: net.ParseIP(acmetest.IP)}},
	}}
	mgr := domains.NewManager(domains.Config{
		TLSMode:               "auto",
		HTTPListen:            ":80",
		HTTPSListen:           ":443",
		Resolver:              records,
		PublicIPs:             []string{acmetest.IP},
		ACMEDirectory:         ca.DirectoryURL(),
		DisableExternalLookup: true,
	})
	c.Domains = mgr

	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h := New(c)
	ca.ValidateHTTP01 = func(host, token, want string) error {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+domains.ACMEChallengePrefix+token, nil)
		req.RemoteAddr = "198.51.100.55:44321"
		w := call(h, req)
		if w.Code != http.StatusOK || w.Body.String() != want {
			return errors.New("HTTP-01 challenge failed")
		}
		return nil
	}

	// Both public IP HTTP (port 80) and loopback SSH tunnel (port 80) can reach /install.
	pubWizard := httptest.NewRequest("GET", publicIPOrigin+"/install", nil)
	pubWizard.RemoteAddr = "198.51.100.20:51234"
	if w := call(h, pubWizard); w.Code != 200 {
		t.Fatalf("public IP /install on port 80 failed: %d", w.Code)
	}
	tunnelWizard := httptest.NewRequest("GET", "http://127.0.0.1/install", nil)
	tunnelWizard.RemoteAddr = "127.0.0.1:51235"
	if w := call(h, tunnelWizard); w.Code != 200 {
		t.Fatalf("loopback tunnel /install on port 80 failed: %d", w.Code)
	}

	// Claim over public IP HTTP on port 80.
	statusReq := httptest.NewRequest("GET", publicIPOrigin+prefix+"status", nil)
	statusReq.RemoteAddr = "198.51.100.20:51234"
	statusRes := call(h, statusReq)
	var statusObj map[string]string
	if statusRes.Code != 200 || json.Unmarshal(statusRes.Body.Bytes(), &statusObj) != nil || statusObj["claimCsrf"] == "" {
		t.Fatalf("status failed: %d %s", statusRes.Code, statusRes.Body.String())
	}
	preCookie := statusRes.Result().Cookies()[0]
	if preCookie.Secure {
		t.Fatal("public HTTP status cookie must not be Secure before TLS")
	}

	claimReq := httptest.NewRequest("POST", publicIPOrigin+prefix+"claim", strings.NewReader("code="+code))
	claimReq.RemoteAddr = "198.51.100.20:51234"
	claimReq.Header.Set("Origin", publicIPOrigin)
	claimReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	claimReq.Header.Set("X-CSRF-Token", statusObj["claimCsrf"])
	claimReq.AddCookie(preCookie)
	claimRes := call(h, claimReq)
	var claimObj map[string]string
	if claimRes.Code != 200 || json.Unmarshal(claimRes.Body.Bytes(), &claimObj) != nil || claimObj["csrf"] == "" {
		t.Fatalf("claim failed: %d %s", claimRes.Code, claimRes.Body.String())
	}
	sessCookie := claimRes.Result().Cookies()[0]
	if sessCookie.Secure {
		t.Fatal("public HTTP install session cookie must not be Secure")
	}

	postPublic := func(path string, body any, want int) data {
		t.Helper()
		raw := ""
		if body != nil {
			b, _ := json.Marshal(body)
			raw = string(b)
		}
		r := httptest.NewRequest("POST", publicIPOrigin+path, strings.NewReader(raw))
		r.RemoteAddr = "198.51.100.20:51234"
		r.Header.Set("Origin", publicIPOrigin)
		if raw != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		r.Header.Set("X-CSRF-Token", claimObj["csrf"])
		r.AddCookie(sessCookie)
		w := call(h, r)
		if w.Code != want {
			t.Fatalf("POST %s expected %d, got %d: %s", path, want, w.Code, w.Body.String())
		}
		var out data
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}

	checksObj := postPublic(prefix+"checks", nil, 200)
	if checksObj["origin"] != defaultLoopbackOrigin {
		t.Fatalf("unexpected checks origin: %v", checksObj["origin"])
	}
	dbObj := postPublic(prefix+"database", map[string]string{"kind": "bundled"}, 200)
	dbID := dbObj["databaseId"].(string)

	domObj := postPublic(prefix+"domain", map[string]string{"databaseId": dbID, "domain": "upgraded.example.com"}, 200)
	if domObj["origin"] != "https://upgraded.example.com" {
		t.Fatalf("unexpected domain origin: %v", domObj["origin"])
	}

	pw := rand.Text() + "!9Ab"
	reviewObj := postPublic(prefix+"site", map[string]string{
		"databaseId": dbID, "domain": "upgraded.example.com", "name": "UpgradedSite",
		"email": "owner@example.invalid", "password": pw, "confirm": pw,
		"mode": "production", "currency": "CNY", "timezone": "Asia/Shanghai",
		"origin": defaultLoopbackOrigin,
	}, 200)

	submitObj := postPublic(prefix+"submit", map[string]string{"requestId": reviewObj["requestId"].(string)}, 201)
	if submitObj["redirect"] != "https://upgraded.example.com/login" {
		t.Fatalf("unexpected post-install redirect: %v", submitObj["redirect"])
	}

	// Post-install restrictions: public IP blocked, HTTP bound domain redirects 301 to HTTPS, HTTPS login works.
	for _, p := range []string{"/install", "/login", "/api/v1/install/status"} {
		r := httptest.NewRequest("GET", publicIPOrigin+p, nil)
		r.RemoteAddr = "198.51.100.20:51234"
		if w := call(h, r); w.Code != 403 {
			t.Fatalf("public IP GET %s after install expected 403, got %d", p, w.Code)
		}
	}
	httpDomainReq := httptest.NewRequest("GET", "http://upgraded.example.com/login", nil)
	httpDomainReq.RemoteAddr = "198.51.100.20:51234"
	if w := call(h, httpDomainReq); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "https://upgraded.example.com/login" {
		t.Fatalf("HTTP bound domain expected 301 to HTTPS, got %d %q", w.Code, w.Header().Get("Location"))
	}

	// Restart with the exact same loopback origin (no DS_ORIGIN in env) and verify TLS + login survive.
	c.Domains = domains.NewManager(domains.Config{TLSMode: "auto", HTTPListen: ":80", HTTPSListen: ":443", DisableExternalLookup: true})
	c.Database = install.Database{}
	restarted := New(c)
	if _, err := c.Domains.GetCertificate(&tls.ClientHelloInfo{ServerName: "upgraded.example.com"}); err != nil {
		t.Fatalf("certificate not loaded after restart: %v", err)
	}
	httpsLogin := httptest.NewRequest("GET", "https://upgraded.example.com/login", nil)
	httpsLogin.RemoteAddr = "198.51.100.20:51234"
	httpsLogin.TLS.ServerName = "upgraded.example.com"
	httpsLogin.Header.Set("Sec-Fetch-Site", "cross-site")
	httpsLogin.Header.Set("Sec-Fetch-Mode", "navigate")
	httpsLogin.Header.Set("Sec-Fetch-Dest", "document")
	if w := call(restarted, httpsLogin); w.Code != 200 {
		t.Fatalf("HTTPS login navigation after restart expected 200, got %d", w.Code)
	}
}
