package domains

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"ds-panel/internal/access"
	"github.com/lib/pq"
)

const domainColumns = `id,host,display_host,is_primary,dns_status,dns_checked_at,dns_ips,dns_error,
 cert_source,cert_status,cert_not_after,cert_issuer,cert_error,cert_checked_at,created_at,updated_at`

// Manager coordinates domain snapshots, DNS verification, custom certificates,
// ACME issuance/renewal, and TLS certificate serving.
type Manager struct {
	tlsMode            string
	httpListen         string
	httpsListen        string
	defaultACMEEmail   string
	defaultACMEStaging bool
	acmeDirectory      string
	resolver           Resolver
	publicIP           PublicIPProvider
	acmeHTTPClient     *http.Client
	preferredChallenge string
	renewBefore        time.Duration
	now                func() time.Time

	snap       atomic.Pointer[Snapshot]
	installing atomic.Pointer[InstallBinding]

	certMu sync.RWMutex
	certs  map[string]*tls.Certificate

	chalMu     sync.RWMutex
	httpTokens map[string]string
	alpnCerts  map[string]*tls.Certificate

	issueMu  sync.Mutex
	inFlight map[string]struct{}
}

// NewManager constructs a domain Manager with safe defaults.
func NewManager(cfg Config) *Manager {
	mode := cfg.TLSMode
	if mode != "auto" {
		mode = "off"
	}
	httpListen := cfg.HTTPListen
	if httpListen == "" {
		httpListen = ":80"
	}
	httpsListen := cfg.HTTPSListen
	if httpsListen == "" {
		httpsListen = ":443"
	}
	pub := cfg.PublicIPProvider
	if pub == nil {
		pub = &DefaultPublicIPProvider{
			Configured:            normalizeIPStrings(cfg.PublicIPs),
			DisableExternalLookup: cfg.DisableExternalLookup,
		}
	}
	renewBefore := cfg.RenewBefore
	if renewBefore <= 0 {
		renewBefore = DefaultRenewBefore
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	m := &Manager{
		tlsMode:            mode,
		httpListen:         httpListen,
		httpsListen:        httpsListen,
		defaultACMEEmail:   cfg.DefaultACMEEmail,
		defaultACMEStaging: cfg.DefaultACMEStaging,
		acmeDirectory:      cfg.ACMEDirectory,
		resolver:           cfg.Resolver,
		publicIP:           pub,
		acmeHTTPClient:     cfg.ACMEHTTPClient,
		preferredChallenge: cfg.PreferredChallenge,
		renewBefore:        renewBefore,
		now:                nowFn,
		certs:              make(map[string]*tls.Certificate),
		httpTokens:         make(map[string]string),
		alpnCerts:          make(map[string]*tls.Certificate),
		inFlight:           make(map[string]struct{}),
	}
	initial := &Snapshot{
		Domains:  make(map[string]DomainSummary),
		Settings: DefaultSettings(),
	}
	m.snap.Store(initial)
	return m
}

func (m *Manager) TLSMode() string     { return m.tlsMode }
func (m *Manager) HTTPListen() string  { return m.httpListen }
func (m *Manager) HTTPSListen() string { return m.httpsListen }

// Snapshot returns the latest immutable in-memory domain & settings snapshot.
func (m *Manager) Snapshot() Snapshot {
	if p := m.snap.Load(); p != nil {
		return *p
	}
	return Snapshot{Domains: map[string]DomainSummary{}, Settings: DefaultSettings()}
}

// RuntimeInfo returns runtime TLS listener state and detected server public IPs.
func (m *Manager) RuntimeInfo(ctx context.Context) RuntimeInfo {
	var ips []string
	if m.publicIP != nil {
		if detected, err := m.publicIP.PublicIPs(ctx); err == nil {
			ips = detected
		}
	}
	if ips == nil {
		ips = []string{}
	}
	return RuntimeInfo{
		TLSMode:     m.tlsMode,
		HTTPListen:  m.httpListen,
		HTTPSListen: m.httpsListen,
		PublicIPs:   ips,
	}
}

// CheckDNS resolves host using the Manager's configured Resolver and PublicIPProvider.
func (m *Manager) CheckDNS(ctx context.Context, host string) DNSResult {
	return CheckDNS(ctx, host, m.resolver, m.publicIP)
}

func (m *Manager) tryLockDomain(domainID string) bool {
	m.issueMu.Lock()
	defer m.issueMu.Unlock()
	if _, busy := m.inFlight[domainID]; busy {
		return false
	}
	m.inFlight[domainID] = struct{}{}
	return true
}

func (m *Manager) unlockDomain(domainID string) {
	m.issueMu.Lock()
	delete(m.inFlight, domainID)
	m.issueMu.Unlock()
}

// Refresh reloads bound domains, settings, and active TLS certificates from PostgreSQL.
func (m *Manager) Refresh(ctx context.Context, db *sql.DB, vault Vault) error {
	if db == nil {
		return nil
	}
	settings, err := GetSettings(ctx, db)
	if err != nil {
		return err
	}
	list, err := ListDomains(ctx, db)
	if err != nil {
		return err
	}

	newCerts := make(map[string]*tls.Certificate)
	hasCertByID := make(map[string]bool)
	if vault != nil {
		rows, err := db.QueryContext(ctx, `SELECT d.id, d.host, c.cert_pem, c.key_nonce, c.key_ciphertext
 FROM domain_certificates c
 JOIN site_domains d ON d.id = c.domain_id`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, host, certPEM string
			var nonce, ciphertext []byte
			if err := rows.Scan(&id, &host, &certPEM, &nonce, &ciphertext); err != nil {
				rows.Close()
				return err
			}
			keyPEM, err := vault.OpenSecret("domain:cert:"+id, nonce, ciphertext)
			if err != nil {
				continue
			}
			pair, err := tls.X509KeyPair([]byte(certPEM), keyPEM)
			clear(keyPEM)
			if err != nil {
				continue
			}
			certCopy := pair
			newCerts[host] = &certCopy
			hasCertByID[id] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	summaries := make(map[string]DomainSummary, len(list))
	var primaryHost string
	for _, d := range list {
		if d.IsPrimary {
			primaryHost = d.Host
		}
		summaries[d.Host] = DomainSummary{
			ID:          d.ID,
			Host:        d.Host,
			DisplayHost: d.DisplayHost,
			IsPrimary:   d.IsPrimary,
			DNSStatus:   d.DNSStatus,
			CertStatus:  d.CertStatus,
			HasCert:     hasCertByID[d.ID],
		}
	}

	m.certMu.Lock()
	m.certs = newCerts
	m.certMu.Unlock()

	m.snap.Store(&Snapshot{
		Domains:     summaries,
		PrimaryHost: primaryHost,
		Settings:    settings,
	})
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

type queryRunner interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func formatOptTime(nt sql.NullTime) *string {
	if !nt.Valid {
		return nil
	}
	s := nt.Time.UTC().Format(time.RFC3339)
	return &s
}

func scanDomainRow(s rowScanner) (DomainItem, error) {
	var d DomainItem
	var dnsCheckedAt, certNotAfter, certCheckedAt sql.NullTime
	var dnsIPs pq.StringArray
	var createdAt, updatedAt time.Time

	err := s.Scan(
		&d.ID, &d.Host, &d.DisplayHost, &d.IsPrimary,
		&d.DNSStatus, &dnsCheckedAt, &dnsIPs, &d.DNSError,
		&d.CertSource, &d.CertStatus, &certNotAfter, &d.CertIssuer, &d.CertError, &certCheckedAt,
		&createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DomainItem{}, access.Problem{Status: 404, Code: "domain_not_found"}
	}
	if err != nil {
		return DomainItem{}, err
	}
	d.DNSCheckedAt = formatOptTime(dnsCheckedAt)
	if dnsIPs == nil {
		d.DNSIPs = []string{}
	} else {
		d.DNSIPs = []string(dnsIPs)
	}
	d.CertNotAfter = formatOptTime(certNotAfter)
	d.CertCheckedAt = formatOptTime(certCheckedAt)
	d.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	d.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	return d, nil
}

// ListDomains returns all bound domains ordered with primary first.
func ListDomains(ctx context.Context, q queryRunner) ([]DomainItem, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+domainColumns+` FROM site_domains ORDER BY is_primary DESC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := []DomainItem{}
	for rows.Next() {
		d, err := scanDomainRow(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// GetDomain loads a single domain by ID.
func GetDomain(ctx context.Context, q queryRunner, id string) (DomainItem, error) {
	row := q.QueryRowContext(ctx, `SELECT `+domainColumns+` FROM site_domains WHERE id=$1`, id)
	return scanDomainRow(row)
}

// GetSettings loads the singleton site_domain_settings row.
func GetSettings(ctx context.Context, q queryRunner) (Settings, error) {
	var s Settings
	err := q.QueryRowContext(ctx, `SELECT acme_email,acme_staging,acme_directory,force_https,redirect_to_primary,hsts_enabled,hsts_max_age
 FROM site_domain_settings WHERE singleton`).Scan(
		&s.ACMEEmail, &s.ACMEStaging, &s.ACMEDirectory,
		&s.ForceHTTPS, &s.RedirectToPrimary, &s.HSTSEnabled, &s.HSTSMaxAge,
	)
	return s, err
}

// CreateDomainTx inserts a new bound domain inside tx.
func CreateDomainTx(ctx context.Context, tx *sql.Tx, rawHost string, setPrimary bool) (DomainItem, error) {
	asciiHost, displayHost, err := NormalizeHost(rawHost)
	if err != nil {
		return DomainItem{}, access.Problem{Status: 422, Code: "invalid_domain"}
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('ds-panel/domains',0))`); err != nil {
		return DomainItem{}, err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM site_domains WHERE host=$1)`, asciiHost).Scan(&exists); err != nil {
		return DomainItem{}, err
	}
	if exists {
		return DomainItem{}, access.Problem{Status: 409, Code: "domain_exists"}
	}
	if setPrimary {
		if _, err := tx.ExecContext(ctx, `UPDATE site_domains SET is_primary=false, updated_at=now() WHERE is_primary`); err != nil {
			return DomainItem{}, err
		}
	}
	row := tx.QueryRowContext(ctx, `INSERT INTO site_domains(host,display_host,is_primary)
 VALUES($1,$2,$3) RETURNING `+domainColumns, asciiHost, displayHost, setPrimary)
	return scanDomainRow(row)
}

// DeleteDomainTx deletes a domain (and cascades its certificate) inside tx, returning its host.
func DeleteDomainTx(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var host string
	err := tx.QueryRowContext(ctx, `DELETE FROM site_domains WHERE id=$1 RETURNING host`, id).Scan(&host)
	if errors.Is(err, sql.ErrNoRows) {
		return "", access.Problem{Status: 404, Code: "domain_not_found"}
	}
	return host, err
}

// SetPrimaryTx marks domain id as the sole primary domain inside tx.
func SetPrimaryTx(ctx context.Context, tx *sql.Tx, id string) (DomainItem, error) {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('ds-panel/domains',0))`); err != nil {
		return DomainItem{}, err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM site_domains WHERE id=$1)`, id).Scan(&exists); err != nil {
		return DomainItem{}, err
	}
	if !exists {
		return DomainItem{}, access.Problem{Status: 404, Code: "domain_not_found"}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_domains SET is_primary=false, updated_at=now() WHERE is_primary AND id<>$1`, id); err != nil {
		return DomainItem{}, err
	}
	row := tx.QueryRowContext(ctx, `UPDATE site_domains SET is_primary=true, updated_at=now() WHERE id=$1 RETURNING `+domainColumns, id)
	return scanDomainRow(row)
}

// SaveDNSResultTx persists the outcome of a DNS check inside tx.
func SaveDNSResultTx(ctx context.Context, tx *sql.Tx, id string, res DNSResult) (DomainItem, error) {
	ips := res.ResolvedIPs
	if ips == nil {
		ips = []string{}
	}
	row := tx.QueryRowContext(ctx, `UPDATE site_domains SET
  dns_status=$2,
  dns_checked_at=now(),
  dns_ips=$3,
  dns_error=$4,
  updated_at=now()
 WHERE id=$1
 RETURNING `+domainColumns, id, res.Status, pq.Array(ips), truncateError(res.Error, 500))
	return scanDomainRow(row)
}

// UpdateSettingsTx updates the singleton site_domain_settings row inside tx.
func UpdateSettingsTx(ctx context.Context, tx *sql.Tx, in SettingsInput) (Settings, error) {
	if in.HSTSMaxAge < 0 || in.HSTSMaxAge > 315360000 {
		return Settings{}, access.Problem{Status: 422, Code: "invalid_hsts_max_age"}
	}
	var s Settings
	err := tx.QueryRowContext(ctx, `UPDATE site_domain_settings SET
  acme_email=$1,
  acme_staging=$2,
  force_https=$3,
  redirect_to_primary=$4,
  hsts_enabled=$5,
  hsts_max_age=$6,
  updated_at=now()
 WHERE singleton
 RETURNING acme_email,acme_staging,acme_directory,force_https,redirect_to_primary,hsts_enabled,hsts_max_age`,
		in.ACMEEmail, in.ACMEStaging, in.ForceHTTPS, in.RedirectToPrimary, in.HSTSEnabled, in.HSTSMaxAge,
	).Scan(&s.ACMEEmail, &s.ACMEStaging, &s.ACMEDirectory, &s.ForceHTTPS, &s.RedirectToPrimary, &s.HSTSEnabled, &s.HSTSMaxAge)
	return s, err
}
