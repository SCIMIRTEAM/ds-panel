package domains_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"ds-panel/db/migrations"
	"ds-panel/internal/access"
	"ds-panel/internal/domains"
	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/testpg"
	"golang.org/x/crypto/acme"
)

type mockResolver struct {
	records map[string][]net.IPAddr
	err     error
}

func (r mockResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if r.err != nil {
		return nil, r.err
	}
	ips, ok := r.records[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	return ips, nil
}

type mockPublicIP struct {
	ips []string
	err error
}

func (p mockPublicIP) PublicIPs(_ context.Context) ([]string, error) {
	return p.ips, p.err
}

// testVault performs real AES-256-GCM encryption bound to scope for unit tests.
type testVault struct {
	key []byte
}

func newTestVault() testVault {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return testVault{key: k}
}

func (v testVault) SealSecret(scope string, plaintext []byte) ([]byte, []byte, error) {
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	ct := gcm.Seal(nil, nonce, plaintext, []byte(scope))
	return nonce, ct, nil
}

func (v testVault) OpenSecret(scope string, nonce, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, ciphertext, []byte(scope))
}

func TestNormalizeHostAndIDN(t *testing.T) {
	validCases := []struct {
		raw     string
		ascii   string
		display string
	}{
		{"Example.COM", "example.com", "example.com"},
		{"  sub.Panel.Example.ORG.  ", "sub.panel.example.org", "sub.panel.example.org"},
		{"münchen.de", "xn--mnchen-3ya.de", "münchen.de"},
		{"MÜNCHEN.DE", "xn--mnchen-3ya.de", "münchen.de"},
		{"xn--mnchen-3ya.de", "xn--mnchen-3ya.de", "münchen.de"},
		{"中文.example.com", "xn--fiq228c.example.com", "中文.example.com"},
		{"中文域名.example.com", "xn--fiq06l2rdsvs.example.com", "中文域名.example.com"},
		{"xn--fiq06l2rdsvs.example.com", "xn--fiq06l2rdsvs.example.com", "中文域名.example.com"},
		{"中文域名。Example。Com", "xn--fiq06l2rdsvs.example.com", "中文域名.example.com"},
		{"例え.jp", "xn--r8jz45g.jp", "例え.jp"},
		{"bücher.example", "xn--bcher-kva.example", "bücher.example"},
		{"a-1.b2.example.co.uk", "a-1.b2.example.co.uk", "a-1.b2.example.co.uk"},
	}
	for _, tc := range validCases {
		gotASCII, gotDisplay, err := domains.NormalizeHost(tc.raw)
		if err != nil {
			t.Errorf("NormalizeHost(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if gotASCII != tc.ascii || gotDisplay != tc.display {
			t.Errorf("NormalizeHost(%q) = (%q, %q), want (%q, %q)", tc.raw, gotASCII, gotDisplay, tc.ascii, tc.display)
		}
	}

	invalidCases := []string{
		"",
		"   ",
		"localhost",
		"sub.localhost",
		"panel.local",
		"sub.panel.local",
		"intranet",
		"127.0.0.1",
		"203.0.113.10",
		"::1",
		"[::1]",
		"2001:db8::1",
		"https://example.com",
		"http://example.com",
		"example.com:443",
		"example.com/path",
		"example.com?a=1",
		"*.example.com",
		"bad host.example.com",
		"bad\x00.example.com",
		"bad\n.example.com",
		".example.com",
		"example.com..",
		"a..example.com",
		"-leading.example.com",
		"trailing-.example.com",
		"ab--cd.example.com",
		"xn--.example.com",
		"xn--invalid!%.example.com",
		"foo.123",
		"foo.a",
		strings.Repeat("a", 64) + ".example.com",
		strings.Repeat("a.", 128) + "com",
	}
	for _, raw := range invalidCases {
		if a, d, err := domains.NormalizeHost(raw); err == nil {
			t.Errorf("NormalizeHost(%q) unexpectedly succeeded: (%q, %q)", raw, a, d)
		}
	}
}

func TestCheckDNS(t *testing.T) {
	ctx := t.Context()
	pub := mockPublicIP{ips: []string{"203.0.113.10", "2001:db8::10"}}

	// OK: IPv4 match
	res := domains.CheckDNS(ctx, "panel.example.com", mockResolver{
		records: map[string][]net.IPAddr{
			"panel.example.com": {{IP: net.ParseIP("198.51.100.5")}, {IP: net.ParseIP("203.0.113.10")}},
		},
	}, pub)
	if res.Status != "ok" || res.Error != "" || len(res.ResolvedIPs) != 2 {
		t.Fatalf("expected ok, got %+v", res)
	}

	// OK: IPv6 match with IDN host
	res = domains.CheckDNS(ctx, "münchen.de", mockResolver{
		records: map[string][]net.IPAddr{
			"xn--mnchen-3ya.de": {{IP: net.ParseIP("2001:db8::10")}},
		},
	}, pub)
	if res.Status != "ok" {
		t.Fatalf("expected IPv6 IDN ok, got %+v", res)
	}

	// Mismatch: resolved IPs exist, none match public IPs
	res = domains.CheckDNS(ctx, "panel.example.com", mockResolver{
		records: map[string][]net.IPAddr{
			"panel.example.com": {{IP: net.ParseIP("198.51.100.99")}},
		},
	}, pub)
	if res.Status != "mismatch" || res.Error == "" || len(res.ResolvedIPs) != 1 {
		t.Fatalf("expected mismatch, got %+v", res)
	}

	// Mismatch: public IP could not be determined
	res = domains.CheckDNS(ctx, "panel.example.com", mockResolver{
		records: map[string][]net.IPAddr{
			"panel.example.com": {{IP: net.ParseIP("203.0.113.10")}},
		},
	}, mockPublicIP{ips: nil})
	if res.Status != "mismatch" || len(res.PublicIPs) != 0 {
		t.Fatalf("expected mismatch when public IP unknown, got %+v", res)
	}

	// Error: DNS lookup failed
	res = domains.CheckDNS(ctx, "missing.example.com", mockResolver{
		records: map[string][]net.IPAddr{},
	}, pub)
	if res.Status != "error" || res.Error == "" || len(res.ResolvedIPs) != 0 {
		t.Fatalf("expected error on lookup failure, got %+v", res)
	}

	// Error: DNS lookup returned empty slice
	res = domains.CheckDNS(ctx, "empty.example.com", mockResolver{
		records: map[string][]net.IPAddr{"empty.example.com": {}},
	}, pub)
	if res.Status != "error" {
		t.Fatalf("expected error on empty DNS result, got %+v", res)
	}
}

func TestValidateCustomCertAndVaultRoundTrip(t *testing.T) {
	now := time.Now().UTC()
	certPEM, keyPEM, _, err := acmetest.SelfSignedCert([]string{"panel.example.com"}, now.Add(-time.Hour), now.Add(48*time.Hour), "Custom Test CA")
	if err != nil {
		t.Fatal(err)
	}

	leaf, normCert, normKey, err := domains.ValidateCustomCert("panel.example.com", certPEM, keyPEM, now)
	if err != nil {
		t.Fatalf("expected valid cert, got %v", err)
	}
	if leaf.Issuer.CommonName != "Custom Test CA" {
		t.Fatalf("unexpected issuer: %q", leaf.Issuer.CommonName)
	}

	// Vault encryption roundtrip + tls.X509KeyPair check
	vault := newTestVault()
	scope := "domain:cert:test-id"
	nonce, ct, err := vault.SealSecret(scope, normKey)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ct), "PRIVATE KEY") {
		t.Fatal("plaintext private key found in ciphertext")
	}
	if _, err := vault.OpenSecret("domain:cert:other-id", nonce, ct); err == nil {
		t.Fatal("wrong scope decrypted secret")
	}
	opened, err := vault.OpenSecret(scope, nonce, ct)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tls.X509KeyPair([]byte(normCert), opened); err != nil {
		t.Fatalf("roundtrip keypair mismatch: %v", err)
	}

	// Hostname mismatch rejected
	if _, _, _, err := domains.ValidateCustomCert("other.example.com", certPEM, keyPEM, now); err == nil {
		t.Fatal("expected hostname mismatch error")
	}

	// Expired cert rejected
	expCert, expKey, _, err := acmetest.SelfSignedCert([]string{"panel.example.com"}, now.Add(-48*time.Hour), now.Add(-time.Hour), "Expired CA")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := domains.ValidateCustomCert("panel.example.com", expCert, expKey, now); err == nil {
		t.Fatal("expected expired cert error")
	}

	// Mismatched keypair rejected
	_, otherKey, _, err := acmetest.SelfSignedCert([]string{"panel.example.com"}, now.Add(-time.Hour), now.Add(48*time.Hour), "Other CA")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := domains.ValidateCustomCert("panel.example.com", certPEM, otherKey, now); err == nil {
		t.Fatal("expected mismatched keypair error")
	}
}

func setupDomainPG(t *testing.T) *sql.DB {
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
	pg.DB.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"CREATE SCHEMA ds_panel",
		"SET search_path TO ds_panel,pg_catalog",
		migrations.Domains,
	} {
		if _, err := pg.DB.Exec(stmt); err != nil {
			t.Fatalf("domain schema setup failed: %v", err)
		}
	}
	return pg.DB
}

func TestACMEChallengeHandlersAndDirectorySelection(t *testing.T) {
	mgr := domains.NewManager(domains.Config{
		TLSMode:               "auto",
		DisableExternalLookup: true,
	})

	// Directory selection order: DB acme_directory > env/config ACMEDirectory > staging > production
	if got := mgr.EffectiveACMEDirectory(domains.Settings{}); got != domains.LetsEncryptProductionURL {
		t.Fatalf("expected production URL, got %q", got)
	}
	if got := mgr.EffectiveACMEDirectory(domains.Settings{ACMEStaging: true}); got != domains.LetsEncryptStagingURL {
		t.Fatalf("expected staging URL, got %q", got)
	}
	if got := mgr.EffectiveACMEDirectory(domains.Settings{ACMEStaging: true, ACMEDirectory: "https://custom.acme.invalid/dir"}); got != "https://custom.acme.invalid/dir" {
		t.Fatalf("expected custom DB directory URL, got %q", got)
	}

	mgrEnv := domains.NewManager(domains.Config{
		ACMEDirectory:         "https://env.acme.invalid/dir",
		DisableExternalLookup: true,
	})
	if got := mgrEnv.EffectiveACMEDirectory(domains.Settings{ACMEStaging: true}); got != "https://env.acme.invalid/dir" {
		t.Fatalf("expected env directory URL, got %q", got)
	}

	// Path validation rejects traversal & bad tokens
	for _, bad := range []string{
		"/.well-known/acme-challenge/",
		"/.well-known/acme-challenge/../secret",
		"/.well-known/acme-challenge/a/b",
		"/.well-known/other",
	} {
		if domains.IsACMEChallengePath(bad) {
			t.Errorf("IsACMEChallengePath(%q) should be false", bad)
		}
	}
	if !domains.IsACMEChallengePath("/.well-known/acme-challenge/abc_123-XYZ") {
		t.Fatal("expected valid ACME challenge path")
	}

	// Unknown token returns 404; non-GET returns 405
	w := httptest.NewRecorder()
	mgr.HTTPChallengeHandler(w, httptest.NewRequest(http.MethodGet, "http://example.com/.well-known/acme-challenge/missing-token", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown token, got %d", w.Code)
	}
	w = httptest.NewRecorder()
	mgr.HTTPChallengeHandler(w, httptest.NewRequest(http.MethodPost, "http://example.com/.well-known/acme-challenge/missing-token", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST, got %d", w.Code)
	}

	// Arbitrary SNI ClientHello MUST fail (never auto-issue)
	if _, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "arbitrary.example.com"}); err == nil {
		t.Fatal("expected error for arbitrary unbound SNI")
	}
	if _, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "arbitrary.example.com", SupportedProtos: []string{acme.ALPNProto}}); err == nil {
		t.Fatal("expected error for inactive ALPN challenge")
	}
}

func TestACMEHTTP01AndTLSALPN01IssuanceRenewalAndGuards(t *testing.T) {
	db := setupDomainPG(t)
	ctx := t.Context()
	vault := newTestVault()

	ca, err := acmetest.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()

	mgr := domains.NewManager(domains.Config{
		TLSMode:               "auto",
		ACMEDirectory:         ca.DirectoryURL(),
		ACMEHTTPClient:        ca.Client(),
		DefaultACMEEmail:      "ops@example.com",
		DisableExternalLookup: true,
		PublicIPs:             []string{"203.0.113.10"},
	})

	// Wire real HTTP-01 and TLS-ALPN-01 verifiers to the Manager's handlers!
	ca.ValidateHTTP01 = func(host, token, expectedKeyAuth string) error {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/.well-known/acme-challenge/"+token, nil)
		rec := httptest.NewRecorder()
		mgr.HTTPChallengeHandler(rec, req)
		if rec.Code != http.StatusOK {
			return errors.New("HTTP-01 challenge returned non-200")
		}
		if rec.Body.String() != expectedKeyAuth {
			return errors.New("HTTP-01 key authorization mismatch")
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

	// 1. Strict guard: refuse issuance for unbound domain ID & arbitrary SNI ClientHello.
	if _, err := mgr.IssueCert(ctx, db, vault, "11111111-1111-4111-8111-111111111111"); err == nil {
		t.Fatal("expected refusal for unbound domain ID")
	}
	if _, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "unbound.example.com"}); err == nil {
		t.Fatal("expected refusal for unbound SNI")
	}
	if ca.IssuedCount.Load() != 0 {
		t.Fatal("ACME server should never be called for unbound domain")
	}

	// Create domain A (unchecked DNS) -> MUST refuse issuance!
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	domA, err := domains.CreateDomainTx(ctx, tx, "http01.example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	domB, err := domains.CreateDomainTx(ctx, tx, "alpn01.example.com", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// DNS unchecked -> refused with 422 dns_not_verified
	if _, err := mgr.IssueCert(ctx, db, vault, domA.ID); err == nil {
		t.Fatal("expected refusal when DNS is unchecked")
	} else {
		var p access.Problem
		if !errors.As(err, &p) || p.Status != 422 || p.Code != "dns_not_verified" {
			t.Fatalf("unexpected error for unchecked DNS: %v", err)
		}
	}
	// DNS mismatch -> refused
	tx, _ = db.BeginTx(ctx, nil)
	if _, err := domains.SaveDNSResultTx(ctx, tx, domA.ID, domains.DNSResult{Status: "mismatch", ResolvedIPs: []string{"198.51.100.1"}, Error: "mismatch"}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	if _, err := mgr.IssueCert(ctx, db, vault, domA.ID); err == nil {
		t.Fatal("expected refusal when DNS is mismatch")
	}
	if ca.IssuedCount.Load() != 0 {
		t.Fatal("ACME server called despite DNS mismatch")
	}

	// 2. Mark domA DNS ok and issue via HTTP-01!
	tx, _ = db.BeginTx(ctx, nil)
	if _, err := domains.SaveDNSResultTx(ctx, tx, domA.ID, domains.DNSResult{Status: "ok", ResolvedIPs: []string{"203.0.113.10"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := domains.SaveDNSResultTx(ctx, tx, domB.ID, domains.DNSResult{Status: "ok", ResolvedIPs: []string{"203.0.113.10"}}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()

	// Issue short-lived cert (10 days) via HTTP-01 so we can also test auto-renewal!
	ca.ChallengeTypes = []string{"http-01"}
	ca.CertLifetime = 10 * 24 * time.Hour

	issuedA, err := mgr.IssueCert(ctx, db, vault, domA.ID)
	if err != nil {
		t.Fatalf("HTTP-01 IssueCert failed: %v", err)
	}
	if issuedA.CertStatus != "valid" || issuedA.CertSource != "acme" || issuedA.CertIssuer != "DS-Panel Test ACME CA" || issuedA.CertNotAfter == nil {
		t.Fatalf("unexpected issued domain A: %+v", issuedA)
	}
	if ca.HTTP01Count.Load() != 1 {
		t.Fatalf("expected 1 HTTP-01 verification, got %d", ca.HTTP01Count.Load())
	}

	// Verify GetCertificate serves the issued cert for domA!
	servedA, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "http01.example.com"})
	if err != nil || servedA == nil {
		t.Fatalf("GetCertificate failed for domA: %v", err)
	}
	leafA, err := x509.ParseCertificate(servedA.Certificate[0])
	if err != nil || leafA.VerifyHostname("http01.example.com") != nil {
		t.Fatalf("invalid served cert for domA: %v", err)
	}
	oldSerialA := leafA.SerialNumber.String()

	// 3. Issue domB via TLS-ALPN-01 using a REAL local TLS listener negotiating acme-tls/1!
	tlsLn, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: mgr.GetCertificate,
		NextProtos:     []string{"h2", "http/1.1", acme.ALPNProto},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tlsLn.Close()
	go func() {
		for {
			c, err := tlsLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = conn.(*tls.Conn).Handshake()
			}(c)
		}
	}()

	ca.ValidateTLSALPN01 = func(host string, expectedDigest [32]byte) error {
		conn, err := tls.Dial("tcp", tlsLn.Addr().String(), &tls.Config{
			ServerName:         host,
			NextProtos:         []string{acme.ALPNProto},
			InsecureSkipVerify: true,
		})
		if err != nil {
			return err
		}
		defer conn.Close()
		state := conn.ConnectionState()
		if state.NegotiatedProtocol != acme.ALPNProto || len(state.PeerCertificates) == 0 {
			return errors.New("failed to negotiate acme-tls/1")
		}
		return acmetest.VerifyALPNChallengeCert(&tls.Certificate{Certificate: [][]byte{state.PeerCertificates[0].Raw}}, host, expectedDigest)
	}

	ca.ChallengeTypes = []string{"tls-alpn-01"}
	ca.CertLifetime = 90 * 24 * time.Hour

	issuedB, err := mgr.IssueCert(ctx, db, vault, domB.ID)
	if err != nil {
		t.Fatalf("TLS-ALPN-01 IssueCert failed: %v", err)
	}
	if issuedB.CertStatus != "valid" || ca.TLSALPN01Count.Load() != 1 {
		t.Fatalf("expected TLS-ALPN-01 issuance, got status=%s count=%d", issuedB.CertStatus, ca.TLSALPN01Count.Load())
	}
	// Verify real TLS handshake for issued domB verified against mock CA Root!
	roots := x509.NewCertPool()
	roots.AddCert(ca.CACert)
	clientConn, err := tls.Dial("tcp", tlsLn.Addr().String(), &tls.Config{
		ServerName: "alpn01.example.com",
		RootCAs:    roots,
		NextProtos: []string{"h2", "http/1.1"},
	})
	if err != nil {
		t.Fatalf("real TLS handshake with issued cert failed: %v", err)
	}
	clientConn.Close()

	// Verify ACME account key and cert private keys are encrypted in DB (no plaintext PEM).
	var rawCertKey, rawAcctKey []byte
	if err := db.QueryRowContext(ctx, `SELECT key_ciphertext FROM domain_certificates WHERE domain_id=$1`, domA.ID).Scan(&rawCertKey); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT key_ciphertext FROM acme_accounts WHERE directory=$1`, ca.DirectoryURL()).Scan(&rawAcctKey); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawCertKey), "PRIVATE KEY") || strings.Contains(string(rawAcctKey), "PRIVATE KEY") {
		t.Fatal("private key stored in plaintext in database")
	}

	// 4. Test auto-renewal: domA expires in 10 days (< 30d), domB expires in 90 days (> 30d).
	// Only domA should be renewed!
	ca.ChallengeTypes = []string{"http-01"}
	ca.CertLifetime = 90 * 24 * time.Hour
	events, err := mgr.RenewDue(ctx, db, vault)
	if err != nil {
		t.Fatalf("RenewDue failed: %v", err)
	}
	if len(events) != 1 || events[0].DomainID != domA.ID || !events[0].Success {
		t.Fatalf("expected only domA renewed, got %+v", events)
	}
	servedA2, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "http01.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	leafA2, err := x509.ParseCertificate(servedA2.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leafA2.SerialNumber.String() == oldSerialA {
		t.Fatal("renewed certificate did not replace old certificate in TLS cache")
	}
	// Running RenewDue again should now renew 0 domains since both have 90-day certs!
	events2, err := mgr.RenewDue(ctx, db, vault)
	if err != nil || len(events2) != 0 {
		t.Fatalf("expected 0 renewals on second pass, got %+v (err=%v)", events2, err)
	}
}
