// Package mofang shares account loading and wire conventions between the two
// built-in member API adapters.
package mofang

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
)

const (
	Finance = "mofang-finance"
	V10     = "mofang-v10"
)

func Builtin(plugin string) bool { return plugin == Finance || plugin == V10 }

var validGateway = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

type Config struct {
	Username       string `json:"username,omitempty"`
	APIMode        string `json:"apiMode,omitempty"`
	Gateway        string `json:"gateway,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

func (c *Config) Normalize(plugin string) bool {
	c.Username = strings.TrimSpace(c.Username)
	c.Gateway = strings.TrimSpace(c.Gateway)
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = 15
	}
	if c.Username == "" || len(c.Username) > 256 || strings.IndexFunc(c.Username, unicode.IsControl) >= 0 || c.TimeoutSeconds < 3 || c.TimeoutSeconds > 60 {
		return false
	}
	if plugin == V10 {
		if c.APIMode != "" {
			return false
		}
		return c.Gateway == "" || validGateway.MatchString(c.Gateway)
	}
	if c.Gateway != "" {
		return false
	}
	if c.APIMode == "" {
		c.APIMode = "auto"
	}
	return c.APIMode == "auto" || c.APIMode == "legacy" || c.APIMode == "v1"
}

func (c Config) EffectiveGateway() string {
	if c.Gateway == "" {
		return "credit"
	}
	return c.Gateway
}

func (s *Session) Gateway() string {
	return s.account.EffectiveGateway()
}

type Summary struct {
	Config
	EndpointID       string `json:"endpointId"`
	EndpointName     string `json:"endpointName"`
	SecretConfigured bool   `json:"secretConfigured"`
}

// Credentials is serialized only inside the account's scoped Vault envelope.
type Credentials struct {
	APISecret       string `json:"apiSecret"`
	OperatePassword string `json:"operatePassword,omitempty"`
}

type Account struct {
	Config
	Endpoint    platform.EndpointPolicy
	Version     int64
	Credentials Credentials `json:"-"`
}

type Loader func(ctx context.Context, id string) (Account, error)

func PGLoader(db *sql.DB, vault install.Vault, plugin string) Loader {
	return func(ctx context.Context, id string) (Account, error) {
		var a Account
		var raw, nonce, cipher []byte
		scope := "upstream_account:" + id
		err := db.QueryRowContext(ctx, `SELECT a.version,a.config,e.id,e.base_url,e.status,e.allow_local,s.nonce,s.ciphertext
 FROM upstream_accounts a JOIN authorized_endpoints e ON e.id=a.endpoint_id
 JOIN secrets s ON s.id=a.secret_ref AND s.scope=$3
 WHERE a.id=$1 AND a.status='enabled' AND a.plugin_id=$2`, id, plugin, scope).Scan(&a.Version, &raw, &a.Endpoint.ID, &a.Endpoint.BaseURL, &a.Endpoint.Status, &a.Endpoint.AllowLocal, &nonce, &cipher)
		if err != nil || json.Unmarshal(raw, &a.Config) != nil || !a.Normalize(plugin) {
			return Account{}, upstream.ErrNoAdapter
		}
		secret, err := vault.OpenSecret(scope, nonce, cipher)
		if err != nil {
			return Account{}, err
		}
		defer clear(secret)
		if json.Unmarshal(secret, &a.Credentials) != nil || a.Credentials.APISecret == "" {
			return Account{}, upstream.ErrNoAdapter
		}
		return a, nil
	}
}

func Capabilities(plugin string) upstream.CapabilitySet {
	return upstream.CapabilitySet{
		Catalog: true, AdapterVersion: plugin + "/v1", Cycles: []string{"month", "quarter", "year"},
		Provision: true, Renew: true, SyncStatus: true, Power: true, Reinstall: true,
		Suspend: false, Resume: false, Terminate: false, AsyncQuery: false, Idempotent: false,
	}
}

type UnsupportedOperations struct{}

func (UnsupportedOperations) Suspend(context.Context, upstream.SuspendRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (UnsupportedOperations) Resume(context.Context, upstream.ResumeRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (UnsupportedOperations) Terminate(context.Context, upstream.TerminateRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (UnsupportedOperations) LookupOperation(context.Context, upstream.OperationRef) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
