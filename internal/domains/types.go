package domains

import (
	"net/http"
	"time"
)

const (
	LetsEncryptProductionURL = "https://acme-v02.api.letsencrypt.org/directory"
	LetsEncryptStagingURL    = "https://acme-staging-v02.api.letsencrypt.org/directory"
	DefaultRenewBefore       = 30 * 24 * time.Hour
	ACMEChallengePrefix      = "/.well-known/acme-challenge/"
)

// Vault seals and opens domain private keys and ACME account keys.
// Satisfied directly by install.Vault.
type Vault interface {
	SealSecret(scope string, plaintext []byte) (nonce []byte, ciphertext []byte, err error)
	OpenSecret(scope string, nonce, ciphertext []byte) ([]byte, error)
}

// DomainItem matches the public admin API JSON representation of site_domains.
type DomainItem struct {
	ID            string   `json:"id"`
	Host          string   `json:"host"`
	DisplayHost   string   `json:"displayHost"`
	IsPrimary     bool     `json:"isPrimary"`
	DNSStatus     string   `json:"dnsStatus"`
	DNSCheckedAt  *string  `json:"dnsCheckedAt,omitempty"`
	DNSIPs        []string `json:"dnsIps"`
	DNSError      string   `json:"dnsError"`
	CertSource    string   `json:"certSource"`
	CertStatus    string   `json:"certStatus"`
	CertNotAfter  *string  `json:"certNotAfter,omitempty"`
	CertIssuer    string   `json:"certIssuer"`
	CertError     string   `json:"certError"`
	CertCheckedAt *string  `json:"certCheckedAt,omitempty"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
}

// Settings matches the JSON representation of site_domain_settings.
type Settings struct {
	ACMEEmail         string `json:"acmeEmail"`
	ACMEStaging       bool   `json:"acmeStaging"`
	ACMEDirectory     string `json:"-"`
	ForceHTTPS        bool   `json:"forceHttps"`
	RedirectToPrimary bool   `json:"redirectToPrimary"`
	HSTSEnabled       bool   `json:"hstsEnabled"`
	HSTSMaxAge        int    `json:"hstsMaxAge"`
}

// SettingsInput is the decoded request body for PUT /api/v1/admin/domains/settings.
type SettingsInput struct {
	ACMEEmail         string `json:"acmeEmail"`
	ACMEStaging       bool   `json:"acmeStaging"`
	ForceHTTPS        bool   `json:"forceHttps"`
	RedirectToPrimary bool   `json:"redirectToPrimary"`
	HSTSEnabled       bool   `json:"hstsEnabled"`
	HSTSMaxAge        int    `json:"hstsMaxAge"`
}

// RuntimeInfo describes the active TLS listener configuration and detected IPs.
type RuntimeInfo struct {
	TLSMode     string   `json:"tlsMode"`
	HTTPListen  string   `json:"httpListen"`
	HTTPSListen string   `json:"httpsListen"`
	PublicIPs   []string `json:"publicIps"`
}

// DomainSummary is the hot-path read-only view stored in Snapshot.
type DomainSummary struct {
	ID          string
	Host        string
	DisplayHost string
	IsPrimary   bool
	DNSStatus   string
	CertStatus  string
	HasCert     bool
}

// Snapshot holds a consistent immutable view of bound domains and settings.
type Snapshot struct {
	Domains     map[string]DomainSummary
	PrimaryHost string
	Settings    Settings
}

// RenewalEvent records the outcome of renewing a single due certificate.
type RenewalEvent struct {
	DomainID string
	Host     string
	Success  bool
	Error    string
}

// Config configures a Manager instance.
type Config struct {
	TLSMode               string
	HTTPListen            string
	HTTPSListen           string
	DefaultACMEEmail      string
	DefaultACMEStaging    bool
	ACMEDirectory         string
	PublicIPs             []string
	Resolver              Resolver
	PublicIPProvider      PublicIPProvider
	ACMEHTTPClient        *http.Client
	PreferredChallenge    string // "http-01" (default) or "tls-alpn-01"
	RenewBefore           time.Duration
	DisableExternalLookup bool
	Now                   func() time.Time
}

// DefaultSettings returns default domain settings before DB load.
func DefaultSettings() Settings {
	return Settings{
		ForceHTTPS: true,
		HSTSMaxAge: 31536000,
	}
}
