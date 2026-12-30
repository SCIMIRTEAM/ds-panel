package domains

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"ds-panel/internal/access"
	"golang.org/x/crypto/acme"
)

// IsACMEChallengePath reports whether path is a valid HTTP-01 challenge path.
func IsACMEChallengePath(path string) bool {
	_, ok := ExtractACMEChallengeToken(path)
	return ok
}

// ExtractACMEChallengeToken extracts a syntactically safe ACME HTTP-01 token.
func ExtractACMEChallengeToken(path string) (string, bool) {
	if !strings.HasPrefix(path, ACMEChallengePrefix) {
		return "", false
	}
	token := strings.TrimPrefix(path, ACMEChallengePrefix)
	if len(token) == 0 || len(token) > 256 {
		return "", false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return "", false
		}
	}
	return token, true
}

// HTTPChallengeHandler serves active ACME HTTP-01 challenge responses.
func (m *Manager) HTTPChallengeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	token, ok := ExtractACMEChallengeToken(r.URL.Path)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	m.chalMu.RLock()
	keyAuth, found := m.httpTokens[token]
	m.chalMu.RUnlock()
	if !found {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(keyAuth))
	}
}

// GetCertificate resolves TLS certificates for incoming TLS handshakes.
// It serves active TLS-ALPN-01 challenge certificates when acme-tls/1 is negotiated,
// and otherwise serves only cached domain certificates or the verified wizard draft. It NEVER
// initiates ACME issuance on an arbitrary SNI ClientHello.
func (m *Manager) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if hello == nil {
		return nil, errors.New("missing TLS ClientHello")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hello.ServerName), "."))
	if host == "" {
		return nil, errors.New("missing SNI server name")
	}

	if slices.Contains(hello.SupportedProtos, acme.ALPNProto) {
		m.chalMu.RLock()
		cert := m.alpnCerts[host]
		m.chalMu.RUnlock()
		if cert != nil {
			return cert, nil
		}
		return nil, errors.New("no active TLS-ALPN-01 challenge certificate")
	}

	snap := m.Snapshot()
	if _, bound := snap.Domains[host]; !bound {
		if b := m.installing.Load(); b.ValidFor(host) {
			return &b.issued.pair, nil
		}
		return nil, errors.New("domain is not bound")
	}

	m.certMu.RLock()
	cert := m.certs[host]
	m.certMu.RUnlock()
	if cert == nil {
		return nil, errors.New("no certificate available for domain")
	}
	return cert, nil
}

func (m *Manager) setHTTPChallenge(token, keyAuth string) {
	m.chalMu.Lock()
	m.httpTokens[token] = keyAuth
	m.chalMu.Unlock()
}

func (m *Manager) clearHTTPChallenge(token string) {
	m.chalMu.Lock()
	delete(m.httpTokens, token)
	m.chalMu.Unlock()
}

func (m *Manager) setALPNChallenge(host string, cert *tls.Certificate) {
	m.chalMu.Lock()
	m.alpnCerts[strings.ToLower(host)] = cert
	m.chalMu.Unlock()
}

func (m *Manager) clearALPNChallenge(host string) {
	m.chalMu.Lock()
	delete(m.alpnCerts, strings.ToLower(host))
	m.chalMu.Unlock()
}

// EffectiveACMEDirectory selects the ACME directory URL according to settings and config.
func (m *Manager) EffectiveACMEDirectory(settings Settings) string {
	if dir := strings.TrimSpace(settings.ACMEDirectory); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(m.acmeDirectory); dir != "" {
		return dir
	}
	if settings.ACMEStaging || m.defaultACMEStaging {
		return LetsEncryptStagingURL
	}
	return LetsEncryptProductionURL
}

func (m *Manager) effectiveACMEEmail(settings Settings) string {
	if email := strings.TrimSpace(settings.ACMEEmail); email != "" {
		return email
	}
	return strings.TrimSpace(m.defaultACMEEmail)
}

// IssueCert performs ACME certificate issuance for an existing bound domain.
// Strict guard: refuses issuance unless the domain is bound in site_domains AND
// has dns_status == 'ok'.
func (m *Manager) IssueCert(ctx context.Context, db *sql.DB, vault Vault, domainID string) (DomainItem, error) {
	if vault == nil {
		return DomainItem{}, errors.New("vault unavailable")
	}

	// Prevent concurrent ACME issuance for the same domain.
	if !m.tryLockDomain(domainID) {
		return DomainItem{}, access.Problem{Status: 409, Code: "cert_issue_in_progress"}
	}
	defer m.unlockDomain(domainID)

	dom, err := GetDomain(ctx, db, domainID)
	if err != nil {
		return DomainItem{}, err
	}
	if dom.DNSStatus != "ok" {
		return dom, access.Problem{Status: 422, Code: "dns_not_verified"}
	}

	settings, err := GetSettings(ctx, db)
	if err != nil {
		return dom, err
	}

	// Mark pending before starting ACME network operations.
	if _, err := db.ExecContext(ctx, `UPDATE site_domains SET
  cert_source='acme',
  cert_status='pending',
  cert_error='',
  cert_checked_at=now(),
  updated_at=now()
 WHERE id=$1`, domainID); err != nil {
		return dom, err
	}

	fail := func(issueErr error) (DomainItem, error) {
		msg := truncateError(issueErr.Error(), 500)
		row := db.QueryRowContext(ctx, `UPDATE site_domains SET
  cert_status='failed',
  cert_error=$2,
  cert_checked_at=now(),
  updated_at=now()
 WHERE id=$1
 RETURNING `+domainColumns, domainID, msg)
		updated, scanErr := scanDomainRow(row)
		_ = m.Refresh(ctx, db, vault)
		if scanErr == nil {
			return updated, issueErr
		}
		return dom, issueErr
	}

	directory := m.EffectiveACMEDirectory(settings)
	email := m.effectiveACMEEmail(settings)

	client, err := m.loadOrCreateACMEClient(ctx, db, vault, directory, email)
	if err != nil {
		return fail(fmt.Errorf("acme account setup failed: %w", err))
	}

	issued, err := m.requestCertificate(ctx, client, dom.Host)
	if err != nil {
		return fail(err)
	}
	defer clear(issued.keyPEM)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	updated, err := saveCertificate(ctx, tx, vault, domainID, issued)
	if err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}

	_ = m.Refresh(ctx, db, vault)
	return updated, nil
}

type issuedCertificate struct {
	pair            tls.Certificate
	certPEM, keyPEM []byte
}

func (m *Manager) requestCertificate(ctx context.Context, client *acme.Client, host string) (*issuedCertificate, error) {
	order, err := m.authorizeDomainOrder(ctx, client, host)
	if err != nil {
		return nil, fmt.Errorf("acme authorization failed: %w", err)
	}

	order, err = client.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, fmt.Errorf("acme order wait failed: %w", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, errors.New("certificate key generation failed")
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: host},
		DNSNames: []string{host},
	}, leafKey)
	if err != nil {
		return nil, errors.New("certificate request generation failed")
	}

	derChain, _, err := client.CreateCertFromOrder(ctx, order, csrDER, true)
	if err != nil {
		return nil, fmt.Errorf("acme certificate finalization failed: %w", err)
	}
	if len(derChain) == 0 {
		return nil, errors.New("acme server returned empty certificate chain")
	}

	var certBuf bytes.Buffer
	for _, der := range derChain {
		if err := pem.Encode(&certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, errors.New("certificate encoding failed")
		}
	}
	certPEM := certBuf.Bytes()

	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return nil, errors.New("private key marshaling failed")
	}
	defer clear(keyDER)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	defer clear(keyPEM)
	// Sanity check issued cert matches leaf key and hostname.
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, errors.New("issued certificate does not match generated key")
	}
	leaf, err := x509.ParseCertificate(derChain[0])
	if err != nil {
		return nil, errors.New("issued certificate could not be parsed")
	}
	if err := leaf.VerifyHostname(host); err != nil {
		return nil, fmt.Errorf("issued certificate does not match host %s", host)
	}

	if m.now().Before(leaf.NotBefore) || !m.now().Before(leaf.NotAfter) {
		return nil, errors.New("issued certificate outside validity period")
	}
	pair.Leaf = leaf
	return &issuedCertificate{pair, certPEM, bytes.Clone(keyPEM)}, nil
}

func saveCertificate(ctx context.Context, tx *sql.Tx, vault Vault, domainID string, issued *issuedCertificate) (DomainItem, error) {
	leaf := issued.pair.Leaf
	nonce, ciphertext, err := vault.SealSecret("domain:cert:"+domainID, issued.keyPEM)
	if err != nil {
		return DomainItem{}, errors.New("failed to seal certificate key")
	}

	issuer := certIssuerName(leaf)
	notAfter := leaf.NotAfter.UTC()

	if _, err := tx.ExecContext(ctx, `INSERT INTO domain_certificates(domain_id,cert_pem,key_nonce,key_ciphertext,not_after,issuer,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,now())
 ON CONFLICT(domain_id) DO UPDATE SET
  cert_pem=EXCLUDED.cert_pem,
  key_nonce=EXCLUDED.key_nonce,
  key_ciphertext=EXCLUDED.key_ciphertext,
  not_after=EXCLUDED.not_after,
  issuer=EXCLUDED.issuer,
  updated_at=now()`,
		domainID, string(issued.certPEM), nonce, ciphertext, notAfter, issuer); err != nil {
		return DomainItem{}, err
	}

	row := tx.QueryRowContext(ctx, `UPDATE site_domains SET
  cert_source='acme',
  cert_status='valid',
  cert_not_after=$2,
  cert_issuer=$3,
  cert_error='',
  cert_checked_at=now(),
  updated_at=now()
 WHERE id=$1
 RETURNING `+domainColumns, domainID, notAfter, issuer)
	return scanDomainRow(row)
}

func (m *Manager) authorizeDomainOrder(ctx context.Context, client *acme.Client, host string) (*acme.Order, error) {
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(host))
	if err != nil {
		return nil, err
	}
	for _, authzURL := range order.AuthzURLs {
		authz, err := client.GetAuthorization(ctx, authzURL)
		if err != nil {
			return nil, err
		}
		if authz.Status == acme.StatusValid {
			continue
		}
		chal := m.selectChallenge(authz.Challenges)
		if chal == nil {
			return nil, errors.New("no supported ACME challenge (http-01 or tls-alpn-01) offered")
		}
		if err := m.satisfyChallenge(ctx, client, host, authz, chal); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func (m *Manager) selectChallenge(challenges []*acme.Challenge) *acme.Challenge {
	var httpChal, alpnChal *acme.Challenge
	for _, c := range challenges {
		if c == nil {
			continue
		}
		switch c.Type {
		case "http-01":
			if httpChal == nil {
				httpChal = c
			}
		case "tls-alpn-01":
			if alpnChal == nil {
				alpnChal = c
			}
		}
	}
	if m.preferredChallenge == "tls-alpn-01" {
		if alpnChal != nil {
			return alpnChal
		}
		return httpChal
	}
	if httpChal != nil {
		return httpChal
	}
	return alpnChal
}

func (m *Manager) satisfyChallenge(ctx context.Context, client *acme.Client, host string, authz *acme.Authorization, chal *acme.Challenge) error {
	switch chal.Type {
	case "http-01":
		keyAuth, err := client.HTTP01ChallengeResponse(chal.Token)
		if err != nil {
			return err
		}
		m.setHTTPChallenge(chal.Token, keyAuth)
		defer m.clearHTTPChallenge(chal.Token)
	case "tls-alpn-01":
		cert, err := client.TLSALPN01ChallengeCert(chal.Token, host)
		if err != nil {
			return err
		}
		m.setALPNChallenge(host, &cert)
		defer m.clearALPNChallenge(host)
	default:
		return fmt.Errorf("unsupported challenge type %s", chal.Type)
	}

	if _, err := client.Accept(ctx, chal); err != nil {
		return err
	}
	_, err := client.WaitAuthorization(ctx, authz.URI)
	return err
}

func (m *Manager) loadOrCreateACMEClient(ctx context.Context, db *sql.DB, vault Vault, directory, email string) (*acme.Client, error) {
	httpClient := m.acmeHTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}

	var storedEmail, accountURI string
	var nonce, ciphertext []byte
	err := db.QueryRowContext(ctx, `SELECT email,account_uri,key_nonce,key_ciphertext FROM acme_accounts WHERE directory=$1`, directory).
		Scan(&storedEmail, &accountURI, &nonce, &ciphertext)

	if err == nil {
		keyPEM, openErr := vault.OpenSecret("domain:acme:"+directory, nonce, ciphertext)
		if openErr != nil {
			return nil, errors.New("failed to open stored ACME account key")
		}
		defer clear(keyPEM)
		signer, parseErr := parsePrivateKeyPEM(keyPEM)
		if parseErr != nil {
			return nil, errors.New("failed to parse stored ACME account key")
		}
		client := &acme.Client{
			Key:          signer,
			DirectoryURL: directory,
			HTTPClient:   httpClient,
			KID:          acme.KeyID(accountURI),
		}
		if accountURI == "" {
			acc, regErr := registerACMEAccount(ctx, client, email)
			if regErr != nil {
				return nil, regErr
			}
			accountURI = acc.URI
			client.KID = acme.KeyID(accountURI)
			_, _ = db.ExecContext(ctx, `UPDATE acme_accounts SET email=$2,account_uri=$3,updated_at=now() WHERE directory=$1`, directory, email, accountURI)
		} else if email != "" && email != storedEmail {
			_, _ = client.UpdateReg(ctx, &acme.Account{Contact: []string{"mailto:" + email}})
			_, _ = db.ExecContext(ctx, `UPDATE acme_accounts SET email=$2,updated_at=now() WHERE directory=$1`, directory, email)
		}
		return client, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	client, keyPEM, err := newACMEClient(ctx, httpClient, directory, email)
	if err != nil {
		return nil, err
	}
	defer clear(keyPEM)
	if err := saveACMEAccount(ctx, db, vault, directory, email, string(client.KID), keyPEM); err != nil {
		return nil, err
	}
	return client, nil
}

func newACMEClient(ctx context.Context, httpClient *http.Client, directory, email string) (*acme.Client, []byte, error) {
	// Create a new ECDSA P-256 ACME account key.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	defer clear(keyDER)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	client := &acme.Client{
		Key:          key,
		DirectoryURL: directory,
		HTTPClient:   httpClient,
	}
	acc, err := registerACMEAccount(ctx, client, email)
	if err != nil {
		clear(keyPEM)
		return nil, nil, err
	}
	client.KID = acme.KeyID(acc.URI)

	return client, keyPEM, nil
}

func saveACMEAccount(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, vault Vault, directory, email, accountURI string, keyPEM []byte) error {
	newNonce, newCiphertext, err := vault.SealSecret("domain:acme:"+directory, keyPEM)
	if err != nil {
		return errors.New("failed to seal ACME account key")
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO acme_accounts(directory,email,account_uri,key_nonce,key_ciphertext,updated_at)
 VALUES($1,$2,$3,$4,$5,now())
 ON CONFLICT(directory) DO UPDATE SET
  email=EXCLUDED.email,
  account_uri=EXCLUDED.account_uri,
  key_nonce=EXCLUDED.key_nonce,
  key_ciphertext=EXCLUDED.key_ciphertext,
  updated_at=now()`,
		directory, email, accountURI, newNonce, newCiphertext); err != nil {
		return err
	}
	return nil
}

func registerACMEAccount(ctx context.Context, client *acme.Client, email string) (*acme.Account, error) {
	acct := &acme.Account{}
	if email != "" {
		acct.Contact = []string{"mailto:" + email}
	}
	registered, err := client.Register(ctx, acct, acme.AcceptTOS)
	if errors.Is(err, acme.ErrAccountAlreadyExists) {
		return client.GetReg(ctx, "")
	}
	return registered, err
}

func parsePrivateKeyPEM(keyPEM []byte) (crypto.Signer, error) {
	blk, _ := pem.Decode(keyPEM)
	if blk == nil {
		return nil, errors.New("invalid PEM")
	}
	if k, err := x509.ParseECPrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	if k, err := x509.ParsePKCS8PrivateKey(blk.Bytes); err == nil {
		if signer, ok := k.(crypto.Signer); ok {
			return signer, nil
		}
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	return nil, errors.New("unsupported private key type")
}

// RenewDue renews all ACME domains whose certificates expire within RenewBefore
// (default 30 days) and whose dns_status is 'ok'.
func (m *Manager) RenewDue(ctx context.Context, db *sql.DB, vault Vault) ([]RenewalEvent, error) {
	cutoff := m.now().UTC().Add(m.renewBefore)
	rows, err := db.QueryContext(ctx, `SELECT id, host
 FROM site_domains
 WHERE cert_source='acme'
   AND cert_status='valid'
   AND dns_status='ok'
   AND cert_not_after IS NOT NULL
   AND cert_not_after <= $1
 ORDER BY cert_not_after ASC`, cutoff)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		id, host string
	}
	var due []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.host); err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	events := make([]RenewalEvent, 0, len(due))
	for _, c := range due {
		_, err := m.IssueCert(ctx, db, vault, c.id)
		ev := RenewalEvent{DomainID: c.id, Host: c.host, Success: err == nil}
		if err != nil {
			ev.Error = truncateError(err.Error(), 240)
		}
		events = append(events, ev)
	}
	return events, nil
}
