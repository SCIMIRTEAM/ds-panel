package domains

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"

	"golang.org/x/crypto/acme"
)

// InstallBinding is held by one authenticated draft until commit or expiry.
// Neither key is part of a review, a pending file or an HTTP response.
type InstallBinding struct {
	manager    *Manager
	host       string
	dns        DNSResult
	client     *acme.Client
	accountKey []byte
	issued     *issuedCertificate
}

// Close removes the temporary TLS certificate used by the browser's HTTPS check.
func (b *InstallBinding) Close() {
	if b == nil {
		return
	}
	b.manager.installing.CompareAndSwap(b, nil)
	clear(b.accountKey)
	if b.issued != nil {
		clear(b.issued.keyPEM)
	}
}

func (b *InstallBinding) ValidFor(host string) bool {
	return b != nil && b.host == host && b.issued != nil && b.manager.now().Before(b.issued.pair.Leaf.NotAfter)
}

func (b *InstallBinding) Origin() string {
	_, port, _ := net.SplitHostPort(b.manager.httpsListen)
	if port != "" && port != "443" {
		return "https://" + net.JoinHostPort(b.host, port)
	}
	return "https://" + b.host
}

// Require every returned address to match. A stale AAAA alongside a correct A
// record can break both CA validation and the first browser login.
func (b *InstallBinding) CheckDNS(ctx context.Context) string {
	res := b.manager.CheckDNS(ctx, b.host)
	if len(res.ResolvedIPs) == 0 {
		return "dns_missing"
	}
	public := func(ip string) bool {
		addr, err := netip.ParseAddr(ip)
		return err == nil && addr.IsGlobalUnicast() && !addr.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(addr)
	}
	if !slices.ContainsFunc(res.PublicIPs, public) {
		return "public_ip_unknown"
	}
	for _, ip := range res.ResolvedIPs {
		if !public(ip) || !slices.Contains(res.PublicIPs, ip) {
			return "dns_mismatch"
		}
	}
	b.dns = res
	return ""
}

// Keep a registered account for retries, but never publish an uncommitted
// domain to the application access list.
func (m *Manager) BindInstall(ctx context.Context, host string, b *InstallBinding) (*InstallBinding, string) {
	if m == nil || m.tlsMode != "auto" {
		return nil, "tls_disabled"
	}
	if b == nil {
		b = &InstallBinding{manager: m, host: host}
	} else if host != b.host || (b.issued != nil && !b.ValidFor(host)) {
		m.installing.CompareAndSwap(b, nil)
		if b.issued != nil {
			clear(b.issued.keyPEM)
		}
		b = &InstallBinding{manager: m, host: host, client: b.client, accountKey: b.accountKey}
	}
	if reason := b.CheckDNS(ctx); reason != "" {
		return b, reason
	}
	if b.ValidFor(host) {
		return b, ""
	}
	var err error
	if b.client == nil {
		b.client, b.accountKey, err = newACMEClient(ctx, m.acmeHTTPClient, m.EffectiveACMEDirectory(Settings{}), m.effectiveACMEEmail(Settings{}))
		if err != nil {
			return b, installACMEError(err, "acme_account")
		}
	}
	issued, err := m.requestCertificate(ctx, b.client, host)
	if err != nil {
		return b, installACMEError(err, "acme_certificate")
	}
	b.issued = issued
	m.installing.Store(b)
	return b, ""
}

// Map CA failures to fixed codes. Never forward CA details or transport URLs.
func installACMEError(err error, fallback string) string {
	var auth *acme.AuthorizationError
	if errors.As(err, &auth) {
		fallback = "acme_challenge"
		err = errors.Join(auth.Errors...)
	}
	var problem *acme.Error
	if errors.As(err, &problem) {
		switch {
		case problem.StatusCode == 429, strings.HasSuffix(problem.ProblemType, ":rateLimited"):
			return "acme_rate_limit"
		case problem.StatusCode >= 500:
			return "acme_service"
		case strings.HasSuffix(problem.ProblemType, ":badCSR"):
			return "acme_csr"
		case strings.HasSuffix(problem.ProblemType, ":dns"):
			return "dns_missing"
		case strings.HasSuffix(problem.ProblemType, ":caa"):
			return "acme_caa"
		case strings.HasSuffix(problem.ProblemType, ":rejectedIdentifier"):
			return "acme_rejected"
		case strings.HasSuffix(problem.ProblemType, ":connection"), strings.HasSuffix(problem.ProblemType, ":unauthorized"):
			return "acme_challenge"
		}
	}
	var network net.Error
	if errors.As(err, &network) {
		return "acme_network"
	}
	return fallback
}

func (b *InstallBinding) Save(ctx context.Context, tx *sql.Tx, vault Vault) error {
	dom, err := CreateDomainTx(ctx, tx, b.host, true)
	if err != nil {
		return err
	}
	if _, err = SaveDNSResultTx(ctx, tx, dom.ID, b.dns); err != nil {
		return err
	}
	m := b.manager
	email := m.effectiveACMEEmail(Settings{})
	if _, err = tx.ExecContext(ctx, "UPDATE site_domain_settings SET acme_email=$1,acme_staging=$2 WHERE singleton", email, m.defaultACMEStaging); err != nil {
		return err
	}
	if err = saveACMEAccount(ctx, tx, vault, b.client.DirectoryURL, email, string(b.client.KID), b.accountKey); err != nil {
		return err
	}
	_, err = saveCertificate(ctx, tx, vault, dom.ID, b.issued)
	return err
}
