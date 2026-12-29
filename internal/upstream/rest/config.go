// Package rest implements the provider-neutral Generic REST upstream adapter
// over DS-Panel's SSRF-hardened restricted outbound proxy (PLAN.md 7.2).
// It supports only explicit field, cycle and status whitelists with zero
// arbitrary script or template execution.
package rest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
)

const PluginID = "generic-rest"

var (
	safeIdentPattern  = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,40}$`)
	safeHeaderPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{1,31}$`)
	safePathSeg       = regexp.MustCompile(`^[a-zA-Z0-9._:@-]{1,128}$`)
)

// Config holds the non-secret, strictly whitelisted mapping configuration for a
// generic-rest upstream account. Secrets are stored separately in the Vault
// encrypted secrets table and attached only by the host proxy at request time.
type Config struct {
	TimeoutSeconds      int               `json:"timeoutSeconds"`
	AuthScheme          string            `json:"authScheme"` // "bearer" | "header"
	AuthHeader          string            `json:"authHeader,omitempty"`
	SupportsResume      bool              `json:"supportsResume"`
	SupportsLookup      bool              `json:"supportsLookup"`
	RegionMode          string            `json:"regionMode"` // "mapped" | "fixed"
	RegionCode          string            `json:"regionCode,omitempty"`
	AllowedOptionFields []string          `json:"allowedOptionFields,omitempty"`
	CycleMap            map[string]string `json:"cycleMap,omitempty"`
	StatusMap           map[string]string `json:"statusMap,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		TimeoutSeconds: 8,
		AuthScheme:     "bearer",
		SupportsResume: true,
		SupportsLookup: true,
		RegionMode:     "mapped",
		CycleMap: map[string]string{
			"month":   "month",
			"quarter": "quarter",
			"year":    "year",
		},
		StatusMap: DefaultStatusMap(),
	}
}

func DefaultStatusMap() map[string]string {
	return map[string]string{
		"provisioning": upstream.StatusProvisioning,
		"creating":     upstream.StatusProvisioning,
		"active":       upstream.StatusActive,
		"running":      upstream.StatusActive,
		"suspended":    upstream.StatusSuspended,
		"paused":       upstream.StatusSuspended,
		"terminating":  upstream.StatusTerminating,
		"deleting":     upstream.StatusTerminating,
		"terminated":   upstream.StatusTerminated,
		"destroyed":    upstream.StatusTerminated,
	}
}

// ValidateAndNormalize checks all whitelist constraints and returns a clean,
// normalized copy of Config. Rejects unknown cycles, invalid normalized
// statuses, disallowed auth headers, or unsafe characters.
func (c Config) ValidateAndNormalize() (Config, error) {
	out := c
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = 8
	}
	if out.TimeoutSeconds < 2 || out.TimeoutSeconds > 15 {
		return Config{}, errors.New("timeoutSeconds must be between 2 and 15")
	}
	if out.AuthScheme == "" {
		out.AuthScheme = "bearer"
	}
	switch out.AuthScheme {
	case "bearer":
		out.AuthHeader = ""
	case "header":
		h := strings.TrimSpace(out.AuthHeader)
		if h == "" {
			h = "X-API-Key"
		}
		if !safeHeaderPattern.MatchString(h) || strings.EqualFold(h, "host") || strings.EqualFold(h, "content-type") || strings.EqualFold(h, "content-length") {
			return Config{}, errors.New("invalid authHeader")
		}
		out.AuthHeader = h
	default:
		return Config{}, errors.New("authScheme must be bearer or header")
	}
	if out.RegionMode == "" {
		out.RegionMode = "mapped"
	}
	switch out.RegionMode {
	case "mapped":
		out.RegionCode = ""
	case "fixed":
		rc := strings.TrimSpace(out.RegionCode)
		if !safeIdentPattern.MatchString(rc) || len(rc) > 32 {
			return Config{}, errors.New("fixed regionMode requires valid regionCode")
		}
		out.RegionCode = rc
	default:
		return Config{}, errors.New("regionMode must be mapped or fixed")
	}

	if len(out.AllowedOptionFields) > 24 {
		return Config{}, errors.New("too many allowedOptionFields")
	}
	cleanFields := make([]string, 0, len(out.AllowedOptionFields))
	for _, f := range out.AllowedOptionFields {
		f = strings.TrimSpace(f)
		if !safeIdentPattern.MatchString(f) || slices.Contains(cleanFields, f) {
			return Config{}, errors.New("invalid allowedOptionFields entry")
		}
		cleanFields = append(cleanFields, f)
	}
	out.AllowedOptionFields = cleanFields

	cleanCycles := map[string]string{"month": "month", "quarter": "quarter", "year": "year"}
	if len(out.CycleMap) > 0 {
		cleanCycles = map[string]string{}
		for local, remote := range out.CycleMap {
			if !upstream.ValidCycle(local) || !safeIdentPattern.MatchString(strings.TrimSpace(remote)) {
				return Config{}, errors.New("invalid cycleMap entry")
			}
			cleanCycles[local] = strings.TrimSpace(remote)
		}
	}
	out.CycleMap = cleanCycles

	cleanStatuses := DefaultStatusMap()
	if len(out.StatusMap) > 0 {
		if len(out.StatusMap) > 64 {
			return Config{}, errors.New("too many statusMap entries")
		}
		cleanStatuses = map[string]string{}
		for raw, target := range out.StatusMap {
			raw = strings.ToLower(strings.TrimSpace(raw))
			if !safeIdentPattern.MatchString(raw) {
				return Config{}, errors.New("invalid statusMap key")
			}
			switch target {
			case upstream.StatusProvisioning, upstream.StatusActive, upstream.StatusSuspended, upstream.StatusTerminating, upstream.StatusTerminated:
			default:
				return Config{}, errors.New("invalid statusMap canonical status")
			}
			cleanStatuses[raw] = target
		}
	}
	out.StatusMap = cleanStatuses
	return out, nil
}

func (c Config) SupportedCycles() []string {
	out := make([]string, 0, len(c.CycleMap))
	for _, k := range []string{"month", "quarter", "year"} {
		if _, ok := c.CycleMap[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func (c Config) MapStatus(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return upstream.StatusUnknown
	}
	if mapped, ok := c.StatusMap[norm]; ok {
		return mapped
	}
	return upstream.StatusUnknown
}

func (c Config) FilterOptions(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		if !safeIdentPattern.MatchString(k) {
			continue
		}
		if len(c.AllowedOptionFields) > 0 && !slices.Contains(c.AllowedOptionFields, k) {
			continue
		}
		out[k] = v
	}
	if c.RegionMode == "fixed" && c.RegionCode != "" {
		out["region"] = c.RegionCode
	}
	return out
}

// ResolvedAccount is the runtime view loaded for a single outbound call.
// Secret must be zeroed by the caller immediately after use.
type ResolvedAccount struct {
	AccountID string
	Endpoint  platform.EndpointPolicy
	Config    Config
	Secret    []byte
}

// AccountLoader resolves a generic-rest account's endpoint policy, whitelist
// config and decrypted credential from storage (PostgreSQL or in-memory test).
type AccountLoader interface {
	Load(ctx context.Context, accountID string) (ResolvedAccount, error)
}

// PGAccountLoader loads generic-rest account settings from PostgreSQL and
// unseals the bound Vault secret on demand without caching plaintext secrets.
type PGAccountLoader struct {
	DB          *sql.DB
	Vault       install.Vault
	Environment string
}

func (l PGAccountLoader) Load(ctx context.Context, accountID string) (ResolvedAccount, error) {
	tx, err := l.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ResolvedAccount{}, err
	}
	defer tx.Rollback()

	var pluginID, status string
	var epID, secretRef sql.NullString
	var cfgRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT plugin_id,status,endpoint_id,secret_ref,config
 FROM upstream_accounts WHERE id=$1`, accountID).Scan(&pluginID, &status, &epID, &secretRef, &cfgRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return ResolvedAccount{}, upstream.ErrNoAdapter
	}
	if err != nil {
		return ResolvedAccount{}, err
	}
	if pluginID != PluginID || status != "enabled" || !epID.Valid {
		return ResolvedAccount{}, upstream.ErrNoAdapter
	}

	var ep platform.EndpointPolicy
	err = tx.QueryRowContext(ctx, `SELECT id,base_url,status,allow_local FROM authorized_endpoints WHERE id=$1`, epID.String).Scan(
		&ep.ID, &ep.BaseURL, &ep.Status, &ep.AllowLocal,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ResolvedAccount{}, platform.ErrEndpointUnauthorized
	}
	if err != nil {
		return ResolvedAccount{}, err
	}

	cfg := DefaultConfig()
	if len(cfgRaw) > 0 && string(cfgRaw) != "{}" {
		if err = json.Unmarshal(cfgRaw, &cfg); err != nil {
			return ResolvedAccount{}, err
		}
	}
	cfg, err = cfg.ValidateAndNormalize()
	if err != nil {
		return ResolvedAccount{}, err
	}

	var secret []byte
	if secretRef.Valid {
		var nonce, cipher []byte
		scope := "upstream_account:" + accountID
		err = tx.QueryRowContext(ctx, `SELECT nonce,ciphertext FROM secrets WHERE id=$1 AND scope=$2`, secretRef.String, scope).Scan(&nonce, &cipher)
		if err != nil {
			return ResolvedAccount{}, err
		}
		secret, err = l.Vault.OpenSecret(scope, nonce, cipher)
		if err != nil {
			return ResolvedAccount{}, err
		}
	}
	return ResolvedAccount{
		AccountID: accountID,
		Endpoint:  ep,
		Config:    cfg,
		Secret:    secret,
	}, nil
}

// ParseStoredConfig parses and returns a sanitized Config plus masked metadata
// for admin read views.
func ParseStoredConfig(raw []byte) Config {
	cfg := DefaultConfig()
	if len(raw) > 0 && string(raw) != "{}" {
		_ = json.Unmarshal(raw, &cfg)
	}
	norm, err := cfg.ValidateAndNormalize()
	if err != nil {
		return DefaultConfig()
	}
	return norm
}

// ConfigSummary is exposed to admin UI (never contains plaintext secrets).
type ConfigSummary struct {
	EndpointID       string    `json:"endpointId,omitempty"`
	EndpointName     string    `json:"endpointName,omitempty"`
	EndpointBaseURL  string    `json:"endpointBaseUrl,omitempty"`
	EndpointLocal    bool      `json:"endpointAllowLocal,omitempty"`
	SecretConfigured bool      `json:"secretConfigured"`
	SecretRotatedAt  *time.Time `json:"secretRotatedAt,omitempty"`
	Config           Config    `json:"config"`
}
