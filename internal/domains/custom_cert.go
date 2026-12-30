package domains

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"errors"
	"strings"
	"time"

	"ds-panel/internal/access"
)

const maxPEMSize = 256 << 10

// ValidateCustomCert parses and validates a PEM certificate chain and matching
// private key for host. Never logs or returns private key material in errors.
func ValidateCustomCert(host, certPEM, keyPEM string, now time.Time) (*x509.Certificate, string, []byte, error) {
	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)
	if certPEM == "" || keyPEM == "" || len(certPEM) > maxPEMSize || len(keyPEM) > maxPEMSize {
		return nil, "", nil, access.Problem{Status: 422, Code: "invalid_cert_keypair"}
	}

	// Verify certPEM consists exclusively of CERTIFICATE blocks.
	var certBlocks []*pem.Block
	rest := []byte(certPEM)
	for {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			return nil, "", nil, access.Problem{Status: 422, Code: "invalid_cert_keypair"}
		}
		certBlocks = append(certBlocks, blk)
	}
	if len(certBlocks) == 0 || len(strings.TrimSpace(string(rest))) != 0 {
		return nil, "", nil, access.Problem{Status: 422, Code: "invalid_cert_keypair"}
	}

	// Verify keyPEM contains a single private key block.
	keyBytes := []byte(keyPEM)
	keyBlk, keyRest := pem.Decode(keyBytes)
	if keyBlk == nil || !strings.Contains(keyBlk.Type, "PRIVATE KEY") || len(strings.TrimSpace(string(keyRest))) != 0 {
		return nil, "", nil, access.Problem{Status: 422, Code: "invalid_cert_keypair"}
	}

	pair, err := tls.X509KeyPair([]byte(certPEM), keyBytes)
	if err != nil || len(pair.Certificate) == 0 {
		return nil, "", nil, access.Problem{Status: 422, Code: "invalid_cert_keypair"}
	}

	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, "", nil, access.Problem{Status: 422, Code: "invalid_cert_keypair"}
	}

	if now.After(leaf.NotAfter) {
		return nil, "", nil, access.Problem{Status: 422, Code: "cert_expired"}
	}
	if now.Add(5 * time.Minute).Before(leaf.NotBefore) {
		return nil, "", nil, access.Problem{Status: 422, Code: "cert_not_yet_valid"}
	}

	if err := leaf.VerifyHostname(host); err != nil {
		return nil, "", nil, access.Problem{Status: 422, Code: "cert_host_mismatch"}
	}

	normKey := make([]byte, len(keyBytes))
	copy(normKey, keyBytes)
	return leaf, certPEM + "\n", normKey, nil
}

func certIssuerName(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	if cert.Issuer.CommonName != "" {
		return cert.Issuer.CommonName
	}
	if len(cert.Issuer.Organization) > 0 && cert.Issuer.Organization[0] != "" {
		return cert.Issuer.Organization[0]
	}
	return cert.Issuer.String()
}

// UploadCustomCert validates, encrypts and stores a custom TLS certificate for
// an existing bound domain, then refreshes the in-memory TLS cache.
func (m *Manager) UploadCustomCert(ctx context.Context, db *sql.DB, vault Vault, domainID, certPEM, keyPEM string) (DomainItem, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return DomainItem{}, err
	}
	defer tx.Rollback()

	dom, err := m.UploadCustomCertTx(ctx, tx, vault, domainID, certPEM, keyPEM)
	if err != nil {
		return DomainItem{}, err
	}
	if err := tx.Commit(); err != nil {
		return DomainItem{}, err
	}
	_ = m.Refresh(ctx, db, vault)
	return dom, nil
}

// UploadCustomCertTx performs custom certificate validation and persistence
// inside an existing database transaction. Callers must call Refresh after commit.
func (m *Manager) UploadCustomCertTx(ctx context.Context, tx *sql.Tx, vault Vault, domainID, certPEM, keyPEM string) (DomainItem, error) {
	if vault == nil {
		return DomainItem{}, errors.New("vault unavailable")
	}
	var host string
	err := tx.QueryRowContext(ctx, `SELECT host FROM site_domains WHERE id=$1 FOR UPDATE`, domainID).Scan(&host)
	if errors.Is(err, sql.ErrNoRows) {
		return DomainItem{}, access.Problem{Status: 404, Code: "domain_not_found"}
	}
	if err != nil {
		return DomainItem{}, err
	}

	leaf, normCert, normKey, err := ValidateCustomCert(host, certPEM, keyPEM, m.now().UTC())
	if err != nil {
		return DomainItem{}, err
	}
	defer clear(normKey)

	nonce, ciphertext, err := vault.SealSecret("domain:cert:"+domainID, normKey)
	if err != nil {
		return DomainItem{}, err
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
		domainID, normCert, nonce, ciphertext, notAfter, issuer); err != nil {
		return DomainItem{}, err
	}

	row := tx.QueryRowContext(ctx, `UPDATE site_domains SET
  cert_source='custom',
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
