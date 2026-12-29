package extensions

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/platform"
)

const MaxCatalogBytes = 1 << 20

var (
	ErrMarketOff         = access.Problem{Status: 409, Code: "market_off"}
	ErrMarketUnavailable = access.Problem{Status: 503, Code: "market_unavailable"}
	ErrCatalogInvalid    = access.Problem{Status: 422, Code: "catalog_invalid"}
	ErrReleaseRevoked    = access.Problem{Status: 409, Code: "release_revoked"}
)

type MarketConfig struct {
	Mode       string `json:"mode"`
	EndpointID string `json:"endpointId"`
	CatalogKey string `json:"catalogKey"`
}

type CatalogEntry struct {
	SignatureEnvelope
	Name            string   `json:"name"`
	Kind            string   `json:"kind"`
	License         string   `json:"license"`
	API             string   `json:"api"`
	Core            string   `json:"core"`
	Capabilities    []string `json:"capabilities"`
	Changelog       string   `json:"changelog"`
	DataDestination string   `json:"dataDestination"`
	DisableImpact   string   `json:"disableImpact"`
}

type Catalog struct {
	KeyID     string         `json:"keyId"`
	Entries   []CatalogEntry `json:"entries"`
	Signature string         `json:"signature"`
}

// CatalogSigningPayload authenticates the whole ordered directory (including
// revocations and permissions), independently of each publisher's ZIP signature.
func CatalogSigningPayload(c Catalog) []byte {
	b, _ := json.Marshal(c.Entries)
	return append([]byte("ds-panel-market-v1\n"+c.KeyID+"\n"), b...)
}

type MarketItem struct {
	CatalogEntry
	Source     string   `json:"source"`
	Compatible bool     `json:"compatible"`
	Installed  bool     `json:"installed"`
	UpdateFrom string   `json:"updateFrom,omitempty"`
	CanUpgrade bool     `json:"canUpgrade"`
	Added      []string `json:"added"`
	Removed    []string `json:"removed"`
}

type MarketPackage struct {
	ID            string `json:"id"`
	Version       string `json:"version"`
	Publisher     string `json:"publisher"`
	PackageBase64 string `json:"packageBase64"`
}

func (h *Host) marketKey(ctx context.Context, tx *sql.Tx, id string) (TrustedKey, error) {
	var k TrustedKey
	err := tx.QueryRowContext(ctx, `SELECT key_id,publisher,public_key,status,is_test_key FROM trusted_keys WHERE key_id=$1 FOR SHARE`, id).Scan(&k.KeyID, &k.Publisher, &k.PublicKey, &k.Status, &k.IsTestKey)
	if err != nil || k.Status != "active" || k.IsTestKey && h.Environment != "demo" {
		return k, ErrSignatureRejected
	}
	return k, nil
}

func (h *Host) MarketConfig(ctx context.Context, tx *sql.Tx) (MarketConfig, error) {
	var c MarketConfig
	err := tx.QueryRowContext(ctx, `SELECT mode,coalesce(endpoint_id,''),coalesce(catalog_key,'') FROM market_settings WHERE singleton`).Scan(&c.Mode, &c.EndpointID, &c.CatalogKey)
	return c, err
}

func (h *Host) MarketEndpoint(ctx context.Context, tx *sql.Tx, c MarketConfig) (platform.EndpointPolicy, error) {
	var ep platform.EndpointPolicy
	if c.Mode != "remote" {
		return ep, ErrMarketOff
	}
	err := tx.QueryRowContext(ctx, `SELECT id,base_url,status,allow_local FROM authorized_endpoints WHERE id=$1`, c.EndpointID).Scan(&ep.ID, &ep.BaseURL, &ep.Status, &ep.AllowLocal)
	if err != nil || ep.Status != "enabled" {
		return ep, ErrMarketUnavailable
	}
	return ep, nil
}

func (h *Host) ConfigureMarket(ctx context.Context, tx *sql.Tx, c MarketConfig) error {
	if !slices.Contains([]string{"off", "offline", "remote"}, c.Mode) || (c.Mode == "remote") != (c.EndpointID != "") || (c.Mode == "off") != (c.CatalogKey == "") {
		return ErrInvalidInput
	}
	if c.Mode != "off" {
		if _, err := h.marketKey(ctx, tx, c.CatalogKey); err != nil {
			return err
		}
	}
	if c.Mode == "remote" {
		if _, err := h.MarketEndpoint(ctx, tx, c); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE market_settings SET mode=$1,endpoint_id=nullif($2,''),catalog_key=nullif($3,'') WHERE singleton`, c.Mode, c.EndpointID, c.CatalogKey)
	return err
}

func (c MarketConfig) source() string { return c.Mode + "/" + c.EndpointID + "/" + c.CatalogKey }

func validEntry(e CatalogEntry) bool {
	if !pluginIDPattern.MatchString(e.ID) || !keyIDPattern.MatchString(e.KeyID) || !safeText(e.Name, 96) || !cleanLabel(e.Publisher, 96) ||
		!slices.Contains(AllowedKinds, e.Kind) || !spdxPattern.MatchString(e.License) || len(e.License) > 64 || len(e.Version) > 64 ||
		!cleanLabel(e.Changelog, 1024) || !cleanLabel(e.DataDestination, 512) || !cleanLabel(e.DisableImpact, 512) ||
		e.Size <= 0 || e.Size > MaxPackageBytes || len(e.PackageDigest) != 64 || strings.ToLower(e.PackageDigest) != e.PackageDigest ||
		len(e.Core) > 256 || len(e.API) > 256 || ValidateRange(e.Core) != nil || ValidateRange(e.API) != nil || e.Capabilities == nil {
		return false
	}
	if _, err := hex.DecodeString(e.PackageDigest); err != nil {
		return false
	}
	if _, err := time.Parse(time.RFC3339, e.PublishedAt); err != nil {
		return false
	}
	if _, err := ParseSemver(e.Version); err != nil {
		return false
	}
	for i, cap := range e.Capabilities {
		if !slices.Contains(AllowedCapabilities, cap) || slices.Contains(e.Capabilities[:i], cap) || e.Kind == "theme" && cap != "ui.slot" {
			return false
		}
	}
	return true
}

func validSignature(k TrustedKey, sig string, payload []byte) bool {
	b, err := base64.StdEncoding.DecodeString(sig)
	return err == nil && len(k.PublicKey) == ed25519.PublicKeySize && ed25519.Verify(k.PublicKey, payload, b)
}

func (e CatalogEntry) compatible() bool {
	api, _ := ParseSemver(HostAPIVersion)
	core, _ := ParseSemver(HostCoreVersion)
	a, _ := SatisfiesRange(api, e.API)
	c, _ := SatisfiesRange(core, e.Core)
	return a && c
}

func parseCatalog(raw []byte) (Catalog, error) {
	var c Catalog
	if len(raw) > MaxCatalogBytes || CheckStrictJSON(raw) != nil {
		return c, ErrCatalogInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || c.Entries == nil || len(c.Entries) > 256 {
		return c, ErrCatalogInvalid
	}
	// Require all fields, including an explicit false revocation flag. Disallow
	// casing aliases and null values that encoding/json would silently coerce.
	var input, canonical any
	b, _ := json.Marshal(c)
	if json.Unmarshal(raw, &input) != nil || json.Unmarshal(b, &canonical) != nil || !reflect.DeepEqual(input, canonical) {
		return c, ErrCatalogInvalid
	}
	seen := map[[2]string]bool{}
	for _, e := range c.Entries {
		id := [2]string{e.ID, e.Version}
		if seen[id] || !validEntry(e) {
			return c, ErrCatalogInvalid
		}
		seen[id] = true
	}
	return c, nil
}

func (h *Host) RefreshMarket(ctx context.Context, tx *sql.Tx, expected MarketConfig, raw []byte) (int, error) {
	// Serialize acceptance of a new revocation with installation and activation.
	if _, err := tx.ExecContext(ctx, "SELECT FROM market_settings WHERE singleton FOR UPDATE"); err != nil {
		return 0, err
	}
	cfg, err := h.MarketConfig(ctx, tx)
	if err != nil {
		return 0, err
	}
	if cfg.Mode == "off" || cfg != expected {
		return 0, ErrMarketOff
	}
	c, err := parseCatalog(raw)
	if err != nil {
		return 0, err
	}
	k, err := h.marketKey(ctx, tx, c.KeyID)
	if err != nil || cfg.CatalogKey != c.KeyID || !validSignature(k, c.Signature, CatalogSigningPayload(c)) {
		return 0, ErrSignatureRejected
	}
	for _, e := range c.Entries {
		key, err := h.marketKey(ctx, tx, e.KeyID)
		if err != nil || key.Publisher != e.Publisher || !validSignature(key, e.Signature, SigningPayload(e.SignatureEnvelope)) {
			return 0, ErrSignatureRejected
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE market_entries SET listed=false WHERE listed"); err != nil {
		return 0, err
	}
	for _, e := range c.Entries {
		b, _ := json.Marshal(e)
		result, err := tx.ExecContext(ctx, `INSERT INTO market_entries(publisher,plugin_id,version,key_id,digest,revoked,entry,source,listed)
 VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8,true)
 ON CONFLICT(publisher,plugin_id,version) DO UPDATE SET key_id=excluded.key_id,revoked=excluded.revoked,entry=excluded.entry,source=excluded.source,listed=true
 WHERE market_entries.digest=excluded.digest AND (NOT market_entries.revoked OR excluded.revoked)`,
			e.Publisher, e.ID, e.Version, e.KeyID, e.PackageDigest, e.Revoked, string(b), cfg.source())
		if err != nil {
			return 0, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return 0, ErrConflict
		}
	}
	return len(c.Entries), nil
}

func diffCapabilities(before, after []string) (added, removed []string) {
	added, removed = []string{}, []string{}
	for _, c := range after {
		if !slices.Contains(before, c) {
			added = append(added, c)
		}
	}
	for _, c := range before {
		if !slices.Contains(after, c) {
			removed = append(removed, c)
		}
	}
	return
}

func (h *Host) MarketItems(ctx context.Context, tx *sql.Tx, c MarketConfig) ([]MarketItem, error) {
	items := []MarketItem{}
	if c.Mode == "off" {
		return items, nil
	}
	if _, err := h.marketKey(ctx, tx, c.CatalogKey); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.entry,k.status,coalesce(p.active_version,
 (SELECT version FROM plugin_versions WHERE plugin_id=p.plugin_id AND removed_at IS NULL ORDER BY installed_at DESC LIMIT 1),''),
 v.digest IS NOT NULL,coalesce(p.state,'')
 FROM market_entries e JOIN trusted_keys k ON k.key_id=e.key_id
 LEFT JOIN plugins p ON p.plugin_id=e.plugin_id AND p.publisher=e.publisher AND p.kind=e.entry->>'kind'
 LEFT JOIN plugin_versions v ON v.plugin_id=p.plugin_id AND v.version=e.version AND v.digest=e.digest AND v.removed_at IS NULL
 WHERE e.listed AND e.source=$1 ORDER BY e.plugin_id,e.version`, c.source())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var status, active, state string
		var item MarketItem
		if err := rows.Scan(&b, &status, &active, &item.Installed, &state); err != nil {
			return nil, err
		}
		if json.Unmarshal(b, &item.CatalogEntry) != nil {
			return nil, ErrCatalogInvalid
		}
		item.Revoked = item.Revoked || status != "active"
		item.Compatible = item.compatible()
		item.Source = c.EndpointID
		if c.Mode == "offline" {
			item.Source = "offline"
		}
		old, err := ParseSemver(active)
		next, _ := ParseSemver(item.Version)
		if (state == "enabled" || state == "installed" || state == "disabled") && err == nil && CompareSemver(next, old) > 0 && item.Compatible && !item.Revoked {
			item.CanUpgrade = state == "enabled"
			item.UpdateFrom = active
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, v := range items {
		if v.UpdateFrom == "" {
			continue
		}
		caps, err := loadActiveGrants(ctx, tx, v.ID, v.UpdateFrom, "site")
		if err != nil {
			return nil, err
		}
		items[i].Added, items[i].Removed = diffCapabilities(caps, v.Capabilities)
	}
	return items, nil
}

func (h *Host) MarketEntry(ctx context.Context, tx *sql.Tx, c MarketConfig, in MarketPackage) (CatalogEntry, error) {
	var e CatalogEntry
	if c.Mode == "off" {
		return e, ErrMarketOff
	}
	if _, err := h.marketKey(ctx, tx, c.CatalogKey); err != nil {
		return e, err
	}
	var b []byte
	err := tx.QueryRowContext(ctx, `SELECT entry FROM market_entries WHERE listed AND source=$1 AND plugin_id=$2 AND version=$3 AND publisher=$4`, c.source(), in.ID, in.Version, in.Publisher).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrMissing
	}
	if err != nil {
		return e, err
	}
	if json.Unmarshal(b, &e) != nil {
		return e, ErrCatalogInvalid
	}
	if e.Revoked {
		return e, ErrReleaseRevoked
	}
	if !e.compatible() {
		return e, ErrDependencyRejected
	}
	if _, err := h.marketKey(ctx, tx, e.KeyID); err != nil {
		return e, err
	}
	return e, nil
}

// A review has no persistence effects. Installation repeats the same checks
// against the current catalog and passes the verified ZIP to the local installer.
func (h *Host) verifyMarketPackage(ctx context.Context, tx *sql.Tx, c MarketConfig, in MarketPackage) (*VerifiedPackage, []byte, error) {
	e, err := h.MarketEntry(ctx, tx, c, in)
	if err != nil {
		return nil, nil, err
	}
	b, err := base64.StdEncoding.DecodeString(in.PackageBase64)
	if err != nil || len(b) != e.Size {
		return nil, nil, ErrPackageRejected
	}
	v, err := InspectPackage(b, &e.SignatureEnvelope, h.Environment, func(id string) (TrustedKey, bool, error) {
		k, err := h.marketKey(ctx, tx, id)
		return k, err == nil, err
	})
	if err != nil {
		return nil, nil, ErrPackageRejected
	}
	m := v.Manifest
	if m.Kind != e.Kind || m.Name != e.Name || m.License != e.License || m.Core != e.Core || m.API != e.API || !slices.Equal(m.Capabilities, e.Capabilities) {
		return nil, nil, ErrCatalogInvalid
	}
	return v, b, nil
}

func (h *Host) ReviewMarketPackage(ctx context.Context, tx *sql.Tx, c MarketConfig, in MarketPackage) (string, error) {
	v, _, err := h.verifyMarketPackage(ctx, tx, c, in)
	if err != nil {
		return "", err
	}
	return v.Digest, nil
}

func (h *Host) InstallMarketPackage(ctx context.Context, tx *sql.Tx, actor string, c MarketConfig, in MarketPackage) (VersionView, []string, error) {
	v, b, err := h.verifyMarketPackage(ctx, tx, c, in)
	if err != nil {
		return VersionView{}, nil, err
	}
	return h.registerPackage(ctx, tx, actor, b, v)
}

// Local imports and already staged versions honor learned revocations even
// when the directory is off, unreachable, or no longer lists that release.
func checkRelease(ctx context.Context, tx *sql.Tx, m Manifest, keyID string, lock bool) error {
	if lock {
		if _, err := tx.ExecContext(ctx, "SELECT FROM market_settings WHERE singleton FOR SHARE"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "SELECT FROM trusted_keys WHERE key_id=$1 FOR SHARE", keyID); err != nil {
			return err
		}
	}
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM trusted_keys WHERE key_id=$1 AND status='active' AND publisher=$2)
 AND NOT EXISTS(SELECT FROM market_entries WHERE publisher=$2 AND plugin_id=$3 AND version=$4 AND revoked)`, keyID, m.Publisher, m.ID, m.Version).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrReleaseRevoked
	}
	return nil
}
