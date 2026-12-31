package extensions

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	sdkv1 "ds-panel/sdk/v1"
	"github.com/lib/pq"
)

var (
	keyIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,64}$`)
	endpointPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,64}$`)

	ErrInvalidInput       = access.Problem{Status: 422, Code: "invalid_plugin"}
	ErrMissing            = access.Problem{Status: 404, Code: "not_found"}
	ErrConflict           = access.Problem{Status: 409, Code: "plugin_conflict"}
	ErrInUseServices      = access.Problem{Status: 409, Code: "plugin_in_use_services"}
	ErrInUseOperations    = access.Problem{Status: 409, Code: "plugin_in_use_operations"}
	ErrHasDependents      = access.Problem{Status: 409, Code: "plugin_has_dependents"}
	ErrTestKeyBlocked     = access.Problem{Status: 403, Code: "test_key_forbidden"}
	ErrSignatureRejected  = access.Problem{Status: 422, Code: "signature_invalid"}
	ErrPackageRejected    = access.Problem{Status: 422, Code: "package_invalid"}
	ErrDependencyRejected = access.Problem{Status: 409, Code: "dependency_error"}
	ErrSettingsInvalid    = access.Problem{Status: 422, Code: "invalid_settings"}
	ErrEnableFailed       = access.Problem{Status: 409, Code: "plugin_enable_failed"}
	ErrUpgradeFailed      = access.Problem{Status: 409, Code: "plugin_upgrade_failed"}
	ErrCapabilityApproval = access.Problem{Status: 409, Code: "capability_approval_required"}
)

type SettingsConflictError struct {
	CurrentRevision int         `json:"currentRevision"`
	Diff            []FieldDiff `json:"diff"`
}

func (e SettingsConflictError) Error() string { return "settings_conflict" }

type CapabilityApprovalError struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

func (e CapabilityApprovalError) Error() string { return "capability_approval_required" }

// Host coordinates plugin persistence, verification, settings encryption,
// lifecycle state transitions, hooks and async event deliveries.
type Host struct {
	DB          *sql.DB
	Vault       install.Vault
	Sandbox     *Sandbox
	SiteID      string
	DataDir     string
	Environment string
}

type TrustKeyView struct {
	ID        string     `json:"id"`
	KeyID     string     `json:"keyId"`
	Publisher string     `json:"publisher"`
	PublicKey string     `json:"publicKey"`
	Status    string     `json:"status"`
	IsTestKey bool       `json:"isTestKey"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

type TrustKeyInput struct {
	KeyID     string `json:"keyId"`
	Publisher string `json:"publisher"`
	PublicKey string `json:"publicKey"` // base64 Ed25519 32 bytes
	IsTestKey bool   `json:"isTestKey"`
	Note      string `json:"note"`
}

type EndpointView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	BaseURL    string    `json:"baseUrl"`
	Status     string    `json:"status"`
	AllowLocal bool      `json:"allowLocal"`
	CreatedAt  time.Time `json:"createdAt"`
}

type EndpointInput struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	BaseURL    string `json:"baseUrl"`
	Status     string `json:"status"`
	AllowLocal bool   `json:"allowLocal"`
}

type ImportInput struct {
	PackageBase64 string             `json:"packageBase64"`
	Envelope      *SignatureEnvelope `json:"envelope"`
}

type GrantInput struct {
	PluginID     string   `json:"pluginId"`
	Version      string   `json:"version"`
	Scope        string   `json:"scope"`
	Capabilities []string `json:"capabilities"`
}

type SettingsInput struct {
	PluginID         string         `json:"pluginId"`
	Version          string         `json:"version"`
	Scope            string         `json:"scope"`
	ExpectedRevision int            `json:"expectedRevision"`
	Values           map[string]any `json:"values"`
}

type RestoreSettingsInput struct {
	PluginID       string `json:"pluginId"`
	Scope          string `json:"scope"`
	TargetRevision int    `json:"targetRevision"`
}

type LifecycleInput struct {
	Area                string   `json:"area"`
	Areas               []string `json:"areas,omitempty"`
	PluginID            string   `json:"pluginId"`
	Version             string   `json:"version"`
	ApproveCapabilities []string `json:"approveCapabilities"`
	PurgeData           bool     `json:"purgeData"`
}

type VersionView struct {
	Revoked           bool           `json:"revoked"`
	Version           string         `json:"version"`
	Digest            string         `json:"digest"`
	Manifest          Manifest       `json:"manifest"`
	SupportedAreas    []string       `json:"supportedAreas,omitempty"`
	SettingsSchema    map[string]any `json:"settingsSchema,omitempty"`
	SettingsVersion   int            `json:"settingsVersion"`
	KeyID             string         `json:"keyId,omitempty"`
	SignatureVerified bool           `json:"signatureVerified"`
	PackageSize       int            `json:"packageSize"`
	InstalledAt       time.Time      `json:"installedAt"`
	RemovedAt         *time.Time     `json:"removedAt,omitempty"`
	Grants            []string       `json:"grants"`
}

type SecretView struct {
	Configured bool   `json:"configured"`
	RotatedAt  string `json:"rotatedAt,omitempty"`
}

type SettingsRevisionView struct {
	Revision      int                   `json:"revision"`
	SchemaVersion int                   `json:"schemaVersion"`
	Values        map[string]any        `json:"values"`
	Secrets       map[string]SecretView `json:"secrets"`
	CreatedAt     time.Time             `json:"createdAt"`
}

type InvocationView struct {
	ID          string    `json:"id"`
	CallID      string    `json:"callId"`
	Version     string    `json:"version"`
	Operation   string    `json:"operation"`
	Outcome     string    `json:"outcome"`
	ErrorCode   string    `json:"errorCode,omitempty"`
	SafeMessage string    `json:"safeMessage,omitempty"`
	DurationMs  int       `json:"durationMs"`
	OccurredAt  time.Time `json:"occurredAt"`
}

type PluginView struct {
	ThemeAreas          []string               `json:"themeAreas,omitempty"`
	SupportedAreas      []string               `json:"supportedAreas,omitempty"`
	PluginID            string                 `json:"pluginId"`
	Name                string                 `json:"name"`
	Kind                string                 `json:"kind"`
	Publisher           string                 `json:"publisher"`
	License             string                 `json:"license"`
	ActiveVersion       string                 `json:"activeVersion,omitempty"`
	State               string                 `json:"state"`
	InFlight            int                    `json:"inFlight"`
	ConsecutiveFailures int                    `json:"consecutiveFailures"`
	CircuitOpenUntil    *time.Time             `json:"circuitOpenUntil,omitempty"`
	LastError           string                 `json:"lastError,omitempty"`
	LastErrorAt         *time.Time             `json:"lastErrorAt,omitempty"`
	LastDurationMs      int                    `json:"lastDurationMs"`
	Version             int64                  `json:"version"`
	UpdatedAt           time.Time              `json:"updatedAt"`
	Versions            []VersionView          `json:"versions"`
	Settings            *SettingsRevisionView  `json:"settings,omitempty"`
	SettingsHistory     []SettingsRevisionView `json:"settingsHistory,omitempty"`
	Invocations         []InvocationView       `json:"invocations,omitempty"`
}

func (h *Host) ListTrustKeys(ctx context.Context, tx *sql.Tx) ([]TrustKeyView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,key_id,publisher,public_key,status,is_test_key,note,created_at,revoked_at
 FROM trusted_keys ORDER BY created_at DESC,key_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrustKeyView{}
	for rows.Next() {
		var k TrustKeyView
		var pub []byte
		var rev sql.NullTime
		if err = rows.Scan(&k.ID, &k.KeyID, &k.Publisher, &pub, &k.Status, &k.IsTestKey, &k.Note, &k.CreatedAt, &rev); err != nil {
			return nil, err
		}
		k.PublicKey = base64.StdEncoding.EncodeToString(pub)
		k.CreatedAt = k.CreatedAt.UTC()
		if rev.Valid {
			t := rev.Time.UTC()
			k.RevokedAt = &t
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (h *Host) AddTrustKey(ctx context.Context, tx *sql.Tx, actor string, in TrustKeyInput) (TrustKeyView, error) {
	in.KeyID = strings.TrimSpace(in.KeyID)
	in.Publisher = strings.TrimSpace(in.Publisher)
	in.Note = strings.TrimSpace(in.Note)
	if !keyIDPattern.MatchString(in.KeyID) || !cleanLabel(in.Publisher, 96) || len(in.Note) > 256 {
		return TrustKeyView{}, ErrInvalidInput
	}
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.PublicKey))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return TrustKeyView{}, ErrInvalidInput
	}
	if in.IsTestKey && h.Environment != "demo" {
		return TrustKeyView{}, ErrTestKeyBlocked
	}
	var out TrustKeyView
	err = tx.QueryRowContext(ctx, `INSERT INTO trusted_keys(key_id,publisher,public_key,is_test_key,note,added_by)
 VALUES($1,$2,$3,$4,$5,$6) RETURNING id,key_id,publisher,status,is_test_key,note,created_at`,
		in.KeyID, in.Publisher, pub, in.IsTestKey, in.Note, actor).Scan(
		&out.ID, &out.KeyID, &out.Publisher, &out.Status, &out.IsTestKey, &out.Note, &out.CreatedAt,
	)
	if err != nil {
		var p *pq.Error
		if errors.As(err, &p) {
			if p.Code == "23514" {
				return TrustKeyView{}, ErrTestKeyBlocked
			}
			if p.Code == "23505" {
				return TrustKeyView{}, ErrConflict
			}
		}
		return TrustKeyView{}, err
	}
	out.PublicKey = base64.StdEncoding.EncodeToString(pub)
	out.CreatedAt = out.CreatedAt.UTC()
	return out, nil
}

func (h *Host) RevokeTrustKey(ctx context.Context, tx *sql.Tx, actor, keyID string) error {
	if !keyIDPattern.MatchString(keyID) {
		return ErrInvalidInput
	}
	r, err := tx.ExecContext(ctx, `UPDATE trusted_keys SET status='revoked',revoked_at=clock_timestamp(),revoked_by=$2
 WHERE key_id=$1 AND status='active'`, keyID, actor)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return ErrConflict
	}
	return nil
}

func (h *Host) ListEndpoints(ctx context.Context, tx *sql.Tx) ([]EndpointView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,name,base_url,status,allow_local,created_at FROM authorized_endpoints ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EndpointView{}
	for rows.Next() {
		var e EndpointView
		if err = rows.Scan(&e.ID, &e.Name, &e.BaseURL, &e.Status, &e.AllowLocal, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.CreatedAt = e.CreatedAt.UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

func (h *Host) SaveEndpoint(ctx context.Context, tx *sql.Tx, actor string, in EndpointInput) (EndpointView, error) {
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	if in.Status == "" {
		in.Status = "enabled"
	}
	if !endpointPattern.MatchString(in.ID) || !cleanLabel(in.Name, 96) || (in.Status != "enabled" && in.Status != "disabled") {
		return EndpointView{}, ErrInvalidInput
	}
	if _, err := platform.ValidateEndpointPolicy(platform.EndpointPolicy{
		ID: in.ID, BaseURL: in.BaseURL, Status: "enabled", AllowLocal: in.AllowLocal,
	}, h.Environment); err != nil {
		if errors.Is(err, platform.ErrLocalForbidden) {
			return EndpointView{}, access.Problem{Status: 403, Code: "local_endpoint_forbidden"}
		}
		if errors.Is(err, platform.ErrSSRFBlocked) {
			return EndpointView{}, access.Problem{Status: 422, Code: "endpoint_ssrf_blocked"}
		}
		return EndpointView{}, ErrInvalidInput
	}
	var out EndpointView
	err := tx.QueryRowContext(ctx, `INSERT INTO authorized_endpoints(id,name,base_url,status,allow_local,created_by)
 VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(id) DO UPDATE SET name=EXCLUDED.name,base_url=EXCLUDED.base_url,status=EXCLUDED.status,
 allow_local=EXCLUDED.allow_local,updated_at=clock_timestamp()
 RETURNING id,name,base_url,status,allow_local,created_at`, in.ID, in.Name, in.BaseURL, in.Status, in.AllowLocal, actor).Scan(
		&out.ID, &out.Name, &out.BaseURL, &out.Status, &out.AllowLocal, &out.CreatedAt,
	)
	if err != nil {
		var p *pq.Error
		if errors.As(err, &p) && p.Code == "23514" {
			return EndpointView{}, access.Problem{Status: 403, Code: "local_endpoint_forbidden"}
		}
		return EndpointView{}, err
	}
	out.CreatedAt = out.CreatedAt.UTC()
	return out, nil
}

func (h *Host) ListPlugins(ctx context.Context, tx *sql.Tx, filterID string) ([]PluginView, error) {
	if filterID != "" && !pluginIDPattern.MatchString(filterID) {
		return nil, ErrInvalidInput
	}
	rows, err := tx.QueryContext(ctx, `SELECT plugin_id,name,kind,publisher,license,coalesce(active_version,''),state,
 in_flight,consecutive_failures,circuit_open_until,last_error,last_error_at,last_duration_ms,version,updated_at
 FROM plugins WHERE ($1='' OR plugin_id=$1) AND state<>'uninstalled' ORDER BY plugin_id`, filterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PluginView{}
	for rows.Next() {
		var p PluginView
		var circ, errAt sql.NullTime
		if err = rows.Scan(&p.PluginID, &p.Name, &p.Kind, &p.Publisher, &p.License, &p.ActiveVersion, &p.State,
			&p.InFlight, &p.ConsecutiveFailures, &circ, &p.LastError, &errAt, &p.LastDurationMs, &p.Version, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.UpdatedAt = p.UpdatedAt.UTC()
		if circ.Valid {
			t := circ.Time.UTC()
			p.CircuitOpenUntil = &t
		}
		if errAt.Valid {
			t := errAt.Time.UTC()
			p.LastErrorAt = &t
		}
		p.Versions = []VersionView{}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if filterID != "" && len(out) == 0 {
		return nil, ErrMissing
	}
	for i := range out {
		if err = h.hydratePlugin(ctx, tx, &out[i], filterID != ""); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (h *Host) hydratePlugin(ctx context.Context, tx *sql.Tx, p *PluginView, detail bool) error {
	if p.Kind == "theme" {
		if err := tx.QueryRowContext(ctx, `SELECT ARRAY(SELECT audience FROM theme_bindings WHERE plugin_id=$1 ORDER BY array_position(ARRAY['home','portal','admin'], audience))`, p.PluginID).Scan(pq.Array(&p.ThemeAreas)); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT version,digest,manifest,settings_schema,settings_version,
 coalesce(key_id,''),signature_verified,package_size,storage_path,installed_at,removed_at,
 NOT EXISTS(SELECT FROM trusted_keys k WHERE k.key_id=v.key_id AND k.status='active')
 OR EXISTS(SELECT FROM market_entries e WHERE e.publisher=v.manifest->>'publisher' AND e.plugin_id=v.plugin_id AND e.version=v.version AND e.revoked)
 FROM plugin_versions v WHERE plugin_id=$1 AND removed_at IS NULL ORDER BY installed_at DESC,version DESC`, p.PluginID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v VersionView
		var mRaw, sRaw []byte
		var storagePath string
		var rem sql.NullTime
		if err = rows.Scan(&v.Version, &v.Digest, &mRaw, &sRaw, &v.SettingsVersion,
			&v.KeyID, &v.SignatureVerified, &v.PackageSize, &storagePath, &v.InstalledAt, &rem, &v.Revoked); err != nil {
			return err
		}
		_ = json.Unmarshal(mRaw, &v.Manifest)
		if len(sRaw) > 0 {
			_ = json.Unmarshal(sRaw, &v.SettingsSchema)
		}
		if p.Kind == "theme" {
			var themeDoc *Theme
			if len(v.Manifest.Areas) == 0 && storagePath != "" && h.DataDir != "" {
				themeDoc, _ = h.readTheme(storagePath, v.Digest)
			}
			v.SupportedAreas = EffectiveThemeAreas(v.Manifest, themeDoc)
		}
		v.InstalledAt = v.InstalledAt.UTC()
		if rem.Valid {
			t := rem.Time.UTC()
			v.RemovedAt = &t
		}
		v.Grants = []string{}
		p.Versions = append(p.Versions, v)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if p.Kind == "theme" {
		for _, v := range p.Versions {
			if p.ActiveVersion != "" && v.Version == p.ActiveVersion {
				p.SupportedAreas = v.SupportedAreas
				break
			}
		}
		if len(p.SupportedAreas) == 0 && len(p.Versions) > 0 {
			p.SupportedAreas = p.Versions[0].SupportedAreas
		}
	}
	for i := range p.Versions {
		grants, err := loadActiveGrants(ctx, tx, p.PluginID, p.Versions[i].Version, "site")
		if err != nil {
			return err
		}
		p.Versions[i].Grants = grants
	}

	hist, err := loadSettingsHistory(ctx, tx, p.PluginID, "site", 10)
	if err != nil {
		return err
	}
	if len(hist) > 0 {
		latest := hist[0]
		p.Settings = &latest
	}
	if detail {
		p.SettingsHistory = hist
		inv, err := loadRecentInvocations(ctx, tx, p.PluginID, 20)
		if err != nil {
			return err
		}
		p.Invocations = inv
	}
	return nil
}

func loadActiveGrants(ctx context.Context, tx *sql.Tx, pluginID, version, scope string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT capability FROM plugin_grants
 WHERE plugin_id=$1 AND version=$2 AND scope=$3 AND revoked_at IS NULL ORDER BY capability`, pluginID, version, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var c string
		if err = rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func loadSettingsHistory(ctx context.Context, tx *sql.Tx, pluginID, scope string, limit int) ([]SettingsRevisionView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT revision,schema_version,values,secret_refs,created_at
 FROM plugin_settings WHERE plugin_id=$1 AND scope=$2 ORDER BY revision DESC LIMIT $3`, pluginID, scope, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SettingsRevisionView{}
	for rows.Next() {
		var r SettingsRevisionView
		var vRaw, sRaw []byte
		if err = rows.Scan(&r.Revision, &r.SchemaVersion, &vRaw, &sRaw, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.CreatedAt = r.CreatedAt.UTC()
		r.Values = map[string]any{}
		_ = json.Unmarshal(vRaw, &r.Values)
		metas := map[string]SecretMeta{}
		_ = json.Unmarshal(sRaw, &metas)
		r.Secrets = map[string]SecretView{}
		for field, meta := range metas {
			r.Secrets[field] = SecretView{Configured: meta.SecretID != "", RotatedAt: meta.RotatedAt}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func loadRecentInvocations(ctx context.Context, tx *sql.Tx, pluginID string, limit int) ([]InvocationView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,call_id,version,operation,outcome,error_code,safe_message,duration_ms,occurred_at
 FROM plugin_invocations WHERE plugin_id=$1 ORDER BY occurred_at DESC,id LIMIT $2`, pluginID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InvocationView{}
	for rows.Next() {
		var v InvocationView
		if err = rows.Scan(&v.ID, &v.CallID, &v.Version, &v.Operation, &v.Outcome, &v.ErrorCode, &v.SafeMessage, &v.DurationMs, &v.OccurredAt); err != nil {
			return nil, err
		}
		v.OccurredAt = v.OccurredAt.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

// ImportPackage validates, verifies signature and dependency graph, stages
// read-only package files and registers the version WITHOUT executing code.
func (h *Host) ImportPackage(ctx context.Context, tx *sql.Tx, actor string, in ImportInput) (VersionView, []string, error) {
	zipBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.PackageBase64))
	if err != nil || len(zipBytes) == 0 {
		return VersionView{}, nil, ErrPackageRejected
	}
	lookupKey := func(keyID string) (TrustedKey, bool, error) {
		var k TrustedKey
		err := tx.QueryRowContext(ctx, `SELECT key_id,publisher,public_key,status,is_test_key
 FROM trusted_keys WHERE key_id=$1`, keyID).Scan(&k.KeyID, &k.Publisher, &k.PublicKey, &k.Status, &k.IsTestKey)
		if errors.Is(err, sql.ErrNoRows) {
			return TrustedKey{}, false, nil
		}
		return k, err == nil, err
	}

	verified, err := InspectPackage(zipBytes, in.Envelope, h.Environment, lookupKey)
	if err != nil {
		switch {
		case errors.Is(err, ErrTestKeyForbidden):
			return VersionView{}, nil, ErrTestKeyBlocked
		case errors.Is(err, ErrSignatureRequired), errors.Is(err, ErrInvalidSignature),
			errors.Is(err, ErrUntrustedKey), errors.Is(err, ErrPublisherMismatch):
			return VersionView{}, nil, access.Problem{Status: 422, Code: "signature_invalid"}
		case errors.Is(err, ErrIncompatibleRange), errors.Is(err, ErrDependencyCycle):
			return VersionView{}, nil, ErrDependencyRejected
		default:
			return VersionView{}, nil, ErrPackageRejected
		}
	}

	return h.registerPackage(ctx, tx, actor, zipBytes, verified)
}

func (h *Host) registerPackage(ctx context.Context, tx *sql.Tx, actor string, zipBytes []byte, verified *VerifiedPackage) (VersionView, []string, error) {
	if err := checkRelease(ctx, tx, verified.Manifest, verified.KeyID, true); err != nil {
		return VersionView{}, nil, err
	}
	// Load existing non-uninstalled plugins to verify dependencies and install order.
	known, err := loadInstalledManifests(ctx, tx)
	if err != nil {
		return VersionView{}, nil, err
	}
	order, err := ResolveInstallOrder(verified.Manifest, known)
	if err != nil {
		return VersionView{}, nil, ErrDependencyRejected
	}

	m := verified.Manifest
	mRaw, err := json.Marshal(m)
	if err != nil {
		return VersionView{}, nil, err
	}
	var settingsVer int
	var schemaParam any
	if m.Settings != nil && len(verified.SettingsSchemaRaw) > 0 {
		settingsVer = m.Settings.Version
		schemaParam = string(verified.SettingsSchemaRaw)
	}

	// Check existing plugin row (if re-importing after uninstall or adding a new version).
	var existingState, kind, publisher string
	err = tx.QueryRowContext(ctx, `SELECT state,kind,publisher FROM plugins WHERE plugin_id=$1 FOR UPDATE`, m.ID).Scan(&existingState, &kind, &publisher)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO plugins(plugin_id,name,kind,publisher,license,state)
 VALUES($1,$2,$3,$4,$5,'installed')`, m.ID, m.Name, m.Kind, m.Publisher, m.License)
		if err != nil {
			return VersionView{}, nil, err
		}
	} else if err != nil {
		return VersionView{}, nil, err
	} else {
		if kind != m.Kind || publisher != m.Publisher {
			return VersionView{}, nil, ErrConflict
		}
		nextState := existingState
		if existingState == "uninstalled" {
			nextState = "installed"
		}
		_, err = tx.ExecContext(ctx, `UPDATE plugins SET name=CASE WHEN active_version IS NULL THEN $2 ELSE name END,
 license=CASE WHEN active_version IS NULL THEN $3 ELSE license END,state=$4,version=version+1,updated_at=clock_timestamp()
 WHERE plugin_id=$1`, m.ID, m.Name, m.License, nextState)
		if err != nil {
			return VersionView{}, nil, err
		}
	}

	var existingDigest, existingKey string
	var removedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT digest,removed_at,coalesce(key_id,'') FROM plugin_versions WHERE plugin_id=$1 AND version=$2`, m.ID, m.Version).Scan(&existingDigest, &removedAt, &existingKey)
	if err == nil && (!removedAt.Valid || existingDigest != verified.Digest || existingKey != verified.KeyID) {
		return VersionView{}, nil, ErrConflict
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return VersionView{}, nil, err
	}
	// Never overwrite the active ZIP on a conflicting re-import.
	relPath, storeErr := StorePackage(h.DataDir, m.ID, m.Version, zipBytes)
	if storeErr != nil {
		return VersionView{}, nil, storeErr
	}
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO plugin_versions(
 plugin_id,version,digest,manifest,settings_schema,settings_version,key_id,signature_verified,package_size,storage_path,entry_path,installed_by)
 VALUES($1,$2,$3,$4::jsonb,$5::jsonb,$6,$7,$8,$9,$10,$11,$12)`,
			m.ID, m.Version, verified.Digest, string(mRaw), schemaParam, settingsVer,
			verified.KeyID, verified.SignatureVerified, verified.Size, relPath, m.Entry, actor)
		if err != nil {
			return VersionView{}, nil, err
		}
	} else {
		// Re-importing the exact same digest after uninstall restores removed_at to NULL.
		_, err = tx.ExecContext(ctx, `UPDATE plugin_versions SET removed_at=NULL WHERE plugin_id=$1 AND version=$2`, m.ID, m.Version)
		if err != nil {
			return VersionView{}, nil, err
		}
	}

	return VersionView{
		Version:           m.Version,
		Digest:            verified.Digest,
		Manifest:          m,
		SettingsSchema:    verified.SettingsSchema,
		SettingsVersion:   settingsVer,
		KeyID:             verified.KeyID,
		SignatureVerified: verified.SignatureVerified,
		PackageSize:       verified.Size,
		InstalledAt:       time.Now().UTC(),
		Grants:            []string{},
	}, order, nil
}

func loadInstalledManifests(ctx context.Context, tx *sql.Tx) (map[string]Manifest, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.plugin_id,coalesce(pv_act.manifest,pv_lat.manifest)
 FROM plugins p
 LEFT JOIN plugin_versions pv_act ON pv_act.plugin_id=p.plugin_id AND pv_act.version=p.active_version AND pv_act.removed_at IS NULL
 LEFT JOIN LATERAL (
   SELECT manifest FROM plugin_versions WHERE plugin_id=p.plugin_id AND removed_at IS NULL ORDER BY installed_at DESC LIMIT 1
 ) pv_lat ON true
 WHERE p.state<>'uninstalled'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Manifest{}
	for rows.Next() {
		var id string
		var raw []byte
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			var m Manifest
			if json.Unmarshal(raw, &m) == nil {
				out[id] = m
			}
		}
	}
	return out, rows.Err()
}

// SetGrants updates approved capabilities for a specific plugin version & scope.
func (h *Host) SetGrants(ctx context.Context, tx *sql.Tx, actor string, in GrantInput) ([]string, error) {
	if !pluginIDPattern.MatchString(in.PluginID) || in.Version == "" {
		return nil, ErrInvalidInput
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "site"
	}
	var mRaw []byte
	err := tx.QueryRowContext(ctx, `SELECT v.manifest FROM plugin_versions v JOIN plugins p USING(plugin_id)
 WHERE v.plugin_id=$1 AND v.version=$2 AND v.removed_at IS NULL FOR UPDATE OF p`,
		in.PluginID, in.Version).Scan(&mRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMissing
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err = json.Unmarshal(mRaw, &m); err != nil {
		return nil, err
	}
	desired := []string{}
	for _, c := range in.Capabilities {
		if !slices.Contains(m.Capabilities, c) {
			return nil, ErrInvalidInput
		}
		if !slices.Contains(desired, c) {
			desired = append(desired, c)
		}
	}
	slices.Sort(desired)

	// Revoke grants removed from desired set.
	if _, err = tx.ExecContext(ctx, `UPDATE plugin_grants SET revoked_at=clock_timestamp(),revoked_by=$4
 WHERE plugin_id=$1 AND version=$2 AND scope=$3 AND revoked_at IS NULL AND NOT (capability = ANY($5))`,
		in.PluginID, in.Version, scope, actor, pq.Array(desired)); err != nil {
		return nil, err
	}
	for _, capName := range desired {
		if _, err = tx.ExecContext(ctx, `INSERT INTO plugin_grants(plugin_id,version,capability,scope,granted_by)
 VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, in.PluginID, in.Version, capName, scope, actor); err != nil {
			return nil, err
		}
	}
	return desired, nil
}

// SaveSettings validates against the restricted schema, checks optimistic
// revision concurrency (returning redacted diff on conflict), encrypts x-secret
// values via site Vault, and appends a new immutable settings revision.
func (h *Host) SaveSettings(ctx context.Context, tx *sql.Tx, actor string, in SettingsInput) (SettingsRevisionView, error) {
	if !pluginIDPattern.MatchString(in.PluginID) {
		return SettingsRevisionView{}, ErrInvalidInput
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "site"
	}
	var activeVer string
	err := tx.QueryRowContext(ctx, `SELECT coalesce(active_version,'') FROM plugins WHERE plugin_id=$1 AND state<>'uninstalled' FOR UPDATE`, in.PluginID).Scan(&activeVer)
	if errors.Is(err, sql.ErrNoRows) {
		return SettingsRevisionView{}, ErrMissing
	}
	if err != nil {
		return SettingsRevisionView{}, err
	}
	ver := in.Version
	if ver == "" {
		ver = activeVer
	}
	var schemaRaw []byte
	var schemaVer int
	if ver != "" {
		err = tx.QueryRowContext(ctx, `SELECT settings_schema,settings_version FROM plugin_versions
 WHERE plugin_id=$1 AND version=$2 AND removed_at IS NULL`, in.PluginID, ver).Scan(&schemaRaw, &schemaVer)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT settings_schema,settings_version FROM plugin_versions
 WHERE plugin_id=$1 AND removed_at IS NULL ORDER BY installed_at DESC LIMIT 1`, in.PluginID).Scan(&schemaRaw, &schemaVer)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return SettingsRevisionView{}, ErrMissing
	}
	if err != nil {
		return SettingsRevisionView{}, err
	}
	if len(schemaRaw) == 0 {
		return SettingsRevisionView{}, ErrSettingsInvalid
	}
	schema, err := ValidateSettingsSchema(schemaRaw)
	if err != nil {
		return SettingsRevisionView{}, ErrSettingsInvalid
	}

	// Read current latest settings revision.
	var latestRev int
	var curValsRaw, curSecretsRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT revision,values,secret_refs FROM plugin_settings
 WHERE plugin_id=$1 AND scope=$2 ORDER BY revision DESC LIMIT 1`, in.PluginID, scope).Scan(&latestRev, &curValsRaw, &curSecretsRaw)
	curVals := map[string]any{}
	curSecrets := map[string]SecretMeta{}
	if err == nil {
		_ = json.Unmarshal(curValsRaw, &curVals)
		_ = json.Unmarshal(curSecretsRaw, &curSecrets)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return SettingsRevisionView{}, err
	}

	allowedEndpoints, err := loadEnabledEndpoints(ctx, tx)
	if err != nil {
		return SettingsRevisionView{}, err
	}
	cleanVals, newSecrets, keptSecrets, err := ValidateSettingsValues(schema, in.Values, curSecrets, allowedEndpoints)
	if err != nil {
		return SettingsRevisionView{}, ErrSettingsInvalid
	}

	if in.ExpectedRevision != latestRev {
		return SettingsRevisionView{}, SettingsConflictError{
			CurrentRevision: latestRev,
			Diff:            DiffSettings(schema, curVals, cleanVals, newSecrets),
		}
	}

	// Seal newly provided x-secret values with site Vault and store in secrets table.
	finalSecrets := map[string]SecretMeta{}
	for k, v := range keptSecrets {
		finalSecrets[k] = v
	}
	for field, plain := range newSecrets {
		var secretID string
		if err = tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&secretID); err != nil {
			return SettingsRevisionView{}, err
		}
		secScope := fmt.Sprintf("plugin:%s:%s:%s:%s", in.PluginID, scope, field, secretID)
		nonce, ciphertext, err := h.Vault.SealSecret(secScope, []byte(plain))
		if err != nil {
			return SettingsRevisionView{}, err
		}
		var rotated time.Time
		err = tx.QueryRowContext(ctx, `INSERT INTO secrets(id,scope,key_id,nonce,ciphertext,rotated_at)
 VALUES($1,$2,gen_random_uuid(),$3,$4,clock_timestamp()) RETURNING rotated_at`, secretID, secScope, nonce, ciphertext).Scan(&rotated)
		if err != nil {
			return SettingsRevisionView{}, err
		}
		finalSecrets[field] = SecretMeta{SecretID: secretID, RotatedAt: rotated.UTC().Format(time.RFC3339)}
	}

	valJSON, err := json.Marshal(cleanVals)
	if err != nil {
		return SettingsRevisionView{}, err
	}
	secJSON, err := json.Marshal(finalSecrets)
	if err != nil {
		return SettingsRevisionView{}, err
	}
	if schemaVer < 1 {
		schemaVer = 1
	}
	nextRev := latestRev + 1
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO plugin_settings(plugin_id,scope,schema_version,revision,values,secret_refs,updated_by)
 VALUES($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7) RETURNING created_at`,
		in.PluginID, scope, schemaVer, nextRev, string(valJSON), string(secJSON), actor).Scan(&createdAt)
	if err != nil {
		return SettingsRevisionView{}, err
	}

	secView := map[string]SecretView{}
	for field, meta := range finalSecrets {
		secView[field] = SecretView{Configured: meta.SecretID != "", RotatedAt: meta.RotatedAt}
	}
	return SettingsRevisionView{
		Revision:      nextRev,
		SchemaVersion: schemaVer,
		Values:        cleanVals,
		Secrets:       secView,
		CreatedAt:     createdAt.UTC(),
	}, nil
}

// RestoreSettings appends a new settings revision copying a prior historical revision.
func (h *Host) RestoreSettings(ctx context.Context, tx *sql.Tx, actor string, in RestoreSettingsInput) (SettingsRevisionView, error) {
	if !pluginIDPattern.MatchString(in.PluginID) || in.TargetRevision < 1 {
		return SettingsRevisionView{}, ErrInvalidInput
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "site"
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM plugins WHERE plugin_id=$1 AND state<>'uninstalled')`, in.PluginID).Scan(&exists); err != nil {
		return SettingsRevisionView{}, err
	}
	if !exists {
		return SettingsRevisionView{}, ErrMissing
	}
	var schemaVer int
	var vRaw, sRaw []byte
	err := tx.QueryRowContext(ctx, `SELECT schema_version,values,secret_refs FROM plugin_settings
 WHERE plugin_id=$1 AND scope=$2 AND revision=$3`, in.PluginID, scope, in.TargetRevision).Scan(&schemaVer, &vRaw, &sRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return SettingsRevisionView{}, ErrMissing
	}
	if err != nil {
		return SettingsRevisionView{}, err
	}
	var nextRev int
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO plugin_settings(plugin_id,scope,schema_version,revision,values,secret_refs,updated_by)
 SELECT $1,$2,$3,coalesce(max(revision),0)+1,$4::jsonb,$5::jsonb,$6 FROM plugin_settings WHERE plugin_id=$1 AND scope=$2
 RETURNING revision,created_at`, in.PluginID, scope, schemaVer, string(vRaw), string(sRaw), actor).Scan(&nextRev, &createdAt)
	if err != nil {
		return SettingsRevisionView{}, err
	}
	vals := map[string]any{}
	metas := map[string]SecretMeta{}
	_ = json.Unmarshal(vRaw, &vals)
	_ = json.Unmarshal(sRaw, &metas)
	secView := map[string]SecretView{}
	for field, meta := range metas {
		secView[field] = SecretView{Configured: meta.SecretID != "", RotatedAt: meta.RotatedAt}
	}
	return SettingsRevisionView{
		Revision:      nextRev,
		SchemaVersion: schemaVer,
		Values:        vals,
		Secrets:       secView,
		CreatedAt:     createdAt.UTC(),
	}, nil
}

func loadEnabledEndpoints(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM authorized_endpoints WHERE status='enabled'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

type preparedModule struct {
	keyID           string
	pluginID        string
	version         string
	digest          string
	manifest        Manifest
	theme           *Theme
	settingsSchema  map[string]any
	settingsVersion int
	wasmBytes       []byte
	grants          []string
	settingsVals    map[string]any
	secretRefs      map[string]SecretMeta
	settingsRev     int
}

func (h *Host) loadModuleForCall(ctx context.Context, tx *sql.Tx, pluginID, version string) (*preparedModule, error) {
	var digest, storagePath, entryPath, keyID string
	var mRaw, sRaw []byte
	var sVer int
	err := tx.QueryRowContext(ctx, `SELECT digest,manifest,settings_schema,settings_version,storage_path,entry_path,coalesce(key_id,'')
 FROM plugin_versions WHERE plugin_id=$1 AND version=$2 AND removed_at IS NULL`, pluginID, version).Scan(
		&digest, &mRaw, &sRaw, &sVer, &storagePath, &entryPath, &keyID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMissing
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err = json.Unmarshal(mRaw, &m); err != nil {
		return nil, err
	}
	var schema map[string]any
	if len(sRaw) > 0 {
		schema, _ = ValidateSettingsSchema(sRaw)
	}
	grants, err := loadActiveGrants(ctx, tx, pluginID, version, "site")
	if err != nil {
		return nil, err
	}
	vals := map[string]any{}
	metas := map[string]SecretMeta{}
	var rev int
	var vRaw, srRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT revision,values,secret_refs FROM plugin_settings
 WHERE plugin_id=$1 AND scope='site' ORDER BY revision DESC LIMIT 1`, pluginID).Scan(&rev, &vRaw, &srRaw)
	if err == nil {
		_ = json.Unmarshal(vRaw, &vals)
		_ = json.Unmarshal(srRaw, &metas)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	var wasmBytes []byte
	var themeDoc *Theme
	if m.Kind == "theme" {
		themeDoc, err = h.readTheme(storagePath, digest)
		if err != nil {
			return nil, err
		}
	} else {
		wasmBytes, err = ReadEntryFromDisk(h.DataDir, storagePath, digest, entryPath)
		if err != nil {
			return nil, err
		}
	}
	return &preparedModule{keyID: keyID,
		pluginID: pluginID, version: version, digest: digest, manifest: m, theme: themeDoc,
		settingsSchema: schema, settingsVersion: sVer, wasmBytes: wasmBytes,
		grants: grants, settingsVals: vals, secretRefs: metas, settingsRev: rev,
	}, nil
}

func (h *Host) invokeAndRecord(ctx context.Context, mod *preparedModule, op string, payload any, scenarioCaps []string, isHook bool, timeout time.Duration) (InvokeResponse, error) {
	var callID string
	_ = h.DB.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&callID)
	if callID == "" {
		callID = "00000000-0000-4000-8000-000000000000"
	}
	res, err := h.Sandbox.Invoke(ctx, InvokeRequest{
		CallID:       callID,
		PluginID:     mod.pluginID,
		Version:      mod.version,
		Digest:       mod.digest,
		SiteID:       h.SiteID,
		Scope:        "site",
		Operation:    op,
		Payload:      payload,
		WasmBytes:    mod.wasmBytes,
		ManifestCaps: mod.manifest.Capabilities,
		GrantedCaps:  mod.grants,
		ScenarioCaps: scenarioCaps,
		IsSyncHook:   isHook,
		Settings:     mod.settingsVals,
		KV:           PGKVStore{DB: h.DB},
		Timeout:      timeout,
	})
	durMs := int(res.Duration.Milliseconds())
	outcome := "success"
	errCode := ""
	safeMsg := ""
	if err != nil {
		outcome = "error"
		switch {
		case errors.Is(err, ErrTimeout):
			outcome, errCode, safeMsg = "timeout", "timeout", "plugin invocation timed out"
		case errors.Is(err, ErrCircuitOpen):
			outcome, errCode, safeMsg = "circuit_open", "circuit_open", "plugin circuit breaker open"
		case errors.Is(err, ErrResponseTooLarge):
			errCode, safeMsg = "response_too_large", "plugin response exceeded 256 KiB"
		case errors.Is(err, ErrHostCallLimit):
			errCode, safeMsg = "host_call_limit_exceeded", "plugin exceeded host call limit"
		case errors.Is(err, ErrKVQuotaExceeded):
			errCode, safeMsg = "kv_quota_exceeded", "plugin exceeded KV storage quota"
		case errors.Is(err, ErrConcurrencyLimit):
			errCode, safeMsg = "concurrency_limit", "plugin concurrency limit reached"
		default:
			errCode, safeMsg = "execution_error", "plugin execution failed"
		}
	} else if len(res.Denials) > 0 {
		outcome = "denied"
		errCode = "capability_denied"
		safeMsg = strings.Join(res.Denials, "; ")
		if len(safeMsg) > 200 {
			safeMsg = safeMsg[:200]
		}
	}
	_, _ = h.DB.ExecContext(context.Background(), `INSERT INTO plugin_invocations(call_id,plugin_id,version,operation,outcome,error_code,safe_message,duration_ms)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, callID, mod.pluginID, mod.version, op, outcome, errCode, safeMsg, durMs)
	failures, openUntil := h.Sandbox.CircuitInfo(mod.pluginID)
	var openPtr any
	if !openUntil.IsZero() {
		openPtr = openUntil
	}
	if err != nil {
		_, _ = h.DB.ExecContext(context.Background(), `UPDATE plugins SET consecutive_failures=$2,circuit_open_until=$3,
 last_error=$4,last_error_at=clock_timestamp(),last_duration_ms=$5,updated_at=clock_timestamp() WHERE plugin_id=$1`,
			mod.pluginID, failures, openPtr, errCode+": "+safeMsg, durMs)
	} else if len(res.Denials) > 0 {
		_, _ = h.DB.ExecContext(context.Background(), `UPDATE plugins SET last_error=$2,last_error_at=clock_timestamp(),last_duration_ms=$3,updated_at=clock_timestamp()
 WHERE plugin_id=$1`, mod.pluginID, safeMsg, durMs)
	} else {
		_, _ = h.DB.ExecContext(context.Background(), `UPDATE plugins SET consecutive_failures=0,circuit_open_until=NULL,last_duration_ms=$2,updated_at=clock_timestamp()
 WHERE plugin_id=$1`, mod.pluginID, durMs)
	}
	return res, err
}

// TestConnection runs read-only validateSettings + healthCheck outside DB transactions.
func (h *Host) TestConnection(ctx context.Context, pluginID, version string) (sdkv1.LifecycleResult, int, error) {
	tx, err := h.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return sdkv1.LifecycleResult{}, 0, err
	}
	if version == "" {
		_ = tx.QueryRowContext(ctx, `SELECT coalesce(active_version,(SELECT version FROM plugin_versions WHERE plugin_id=$1 AND removed_at IS NULL ORDER BY installed_at DESC LIMIT 1))
 FROM plugins WHERE plugin_id=$1`, pluginID).Scan(&version)
	}
	mod, err := h.loadModuleForCall(ctx, tx, pluginID, version)
	tx.Rollback()
	if err != nil {
		return sdkv1.LifecycleResult{}, 0, err
	}
	if mod.manifest.Kind == "theme" {
		return sdkv1.LifecycleResult{OK: true, Status: "theme_valid"}, 0, nil
	}
	res, err := h.invokeAndRecord(ctx, mod, "validateSettings", mod.settingsVals, []string{"settings.read"}, false, 5*time.Second)
	if err != nil {
		return sdkv1.LifecycleResult{OK: false, Error: err.Error()}, int(res.Duration.Milliseconds()), err
	}
	var vr sdkv1.LifecycleResult
	if json.Unmarshal(res.Raw, &vr) != nil || !vr.OK {
		return vr, int(res.Duration.Milliseconds()), ErrEnableFailed
	}
	hc, err := h.invokeAndRecord(ctx, mod, "healthCheck", map[string]any{"readOnly": true}, []string{"settings.read"}, false, 5*time.Second)
	if err != nil {
		return sdkv1.LifecycleResult{OK: false, Error: err.Error()}, int(hc.Duration.Milliseconds()), err
	}
	var hr sdkv1.LifecycleResult
	if json.Unmarshal(hc.Raw, &hr) != nil || !hr.OK {
		return hr, int(hc.Duration.Milliseconds()), ErrEnableFailed
	}
	return hr, int((res.Duration + hc.Duration).Milliseconds()), nil
}

// Enable checks dependencies, settings and executes validateSettings,
// healthCheck and onEnable outside DB transactions before atomically enabling.
func (h *Host) Enable(ctx context.Context, actor, pluginID, version string) error {
	return h.EnableForAreas(ctx, actor, pluginID, version, "", nil)
}

func (h *Host) EnableFor(ctx context.Context, actor, pluginID, version, area string) error {
	return h.EnableForAreas(ctx, actor, pluginID, version, area, nil)
}

func (h *Host) EnableForAreas(ctx context.Context, actor, pluginID, version, area string, areas []string) error {
	if !pluginIDPattern.MatchString(pluginID) {
		return ErrInvalidInput
	}
	tx, err := h.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	var curState, curActive string
	err = tx.QueryRowContext(ctx, `SELECT state,coalesce(active_version,'') FROM plugins WHERE plugin_id=$1`, pluginID).Scan(&curState, &curActive)
	if errors.Is(err, sql.ErrNoRows) {
		tx.Rollback()
		return ErrMissing
	}
	if err != nil {
		tx.Rollback()
		return err
	}
	if curState == "uninstalled" || curState == "draining" {
		tx.Rollback()
		return ErrConflict
	}
	if version == "" {
		if curActive != "" {
			version = curActive
		} else {
			_ = tx.QueryRowContext(ctx, `SELECT version FROM plugin_versions WHERE plugin_id=$1 AND removed_at IS NULL ORDER BY installed_at DESC LIMIT 1`, pluginID).Scan(&version)
		}
	}
	mod, err := h.loadModuleForCall(ctx, tx, pluginID, version)
	if err != nil {
		tx.Rollback()
		return err
	}
	if curState == "enabled" && (curActive != version || mod.manifest.Kind != "theme") {
		tx.Rollback()
		return ErrConflict
	}
	if err := checkRelease(ctx, tx, mod.manifest, mod.keyID, false); err != nil {
		tx.Rollback()
		return err
	}
	var targetAreas []string
	if mod.manifest.Kind == "theme" {
		targetAreas, err = resolveTargetAreas(area, areas, EffectiveThemeAreas(mod.manifest, mod.theme))
		if err != nil {
			tx.Rollback()
			return err
		}
	}
	// Verify all dependencies are enabled with compatible versions.
	for depID, depRange := range mod.manifest.Dependencies {
		var depState, depVer string
		err = tx.QueryRowContext(ctx, `SELECT state,coalesce(active_version,'') FROM plugins WHERE plugin_id=$1`, depID).Scan(&depState, &depVer)
		if err != nil || depState != "enabled" {
			tx.Rollback()
			return ErrDependencyRejected
		}
		sv, err := ParseSemver(depVer)
		if err != nil {
			tx.Rollback()
			return ErrDependencyRejected
		}
		if ok, err := SatisfiesRange(sv, depRange); err != nil || !ok {
			tx.Rollback()
			return ErrDependencyRejected
		}
	}
	if mod.settingsSchema != nil && mod.settingsRev == 0 {
		// Check if all required settings can be satisfied by defaults; if not, require saving settings first.
		endpoints, _ := loadEnabledEndpoints(ctx, tx)
		if _, _, _, err := ValidateSettingsValues(mod.settingsSchema, map[string]any{}, nil, endpoints); err != nil {
			tx.Rollback()
			return ErrSettingsInvalid
		}
	}
	tx.Rollback()

	if mod.manifest.Kind != "theme" {
		for _, step := range []string{"validateSettings", "healthCheck", "onEnable"} {
			res, err := h.invokeAndRecord(ctx, mod, step, mod.settingsVals, []string{"settings.read", "kv.own"}, false, 5*time.Second)
			if err != nil {
				return ErrEnableFailed
			}
			var lr sdkv1.LifecycleResult
			if json.Unmarshal(res.Raw, &lr) != nil || !lr.OK {
				_, _ = h.DB.ExecContext(ctx, `UPDATE plugins SET last_error=$2,last_error_at=clock_timestamp() WHERE plugin_id=$1`,
					pluginID, step+" rejected: "+lr.Error)
				return ErrEnableFailed
			}
		}
	}

	wtx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer wtx.Rollback()
	if err = checkRelease(ctx, wtx, mod.manifest, mod.keyID, true); err != nil {
		return err
	}
	result, err := wtx.ExecContext(ctx, `UPDATE plugins SET state='enabled',active_version=$2,name=$5,license=$6,consecutive_failures=0,
 circuit_open_until=NULL,last_error='',version=version+1,updated_at=clock_timestamp()
 WHERE plugin_id=$1 AND state=$3 AND coalesce(active_version,'')=$4`, pluginID, version, curState, curActive, mod.manifest.Name, mod.manifest.License)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrConflict
	}
	if mod.manifest.Kind == "theme" {
		if err = bindTheme(ctx, wtx, pluginID, targetAreas); err != nil {
			return err
		}
	}
	if err = wtx.Commit(); err != nil {
		return err
	}
	h.Sandbox.ResetCircuit(pluginID)
	_ = actor
	return nil
}

func checkPluginInUse(ctx context.Context, tx *sql.Tx, pluginID string, checkDisabledDependents bool) error {
	// 1. Refuse if non-terminated services reference this plugin.
	var hasServices bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE a.plugin_id=$1 AND s.status<>'terminated')`, pluginID).Scan(&hasServices); err != nil {
		return err
	}
	if hasServices {
		return ErrInUseServices
	}
	// 2. Refuse if unresolved upstream operations reference this plugin.
	var hasOps bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM service_operations op JOIN upstream_accounts a ON a.id=op.account_id
 WHERE a.plugin_id=$1 AND op.state IN ('queued','running','pending','checking','uncertain','manual'))`, pluginID).Scan(&hasOps); err != nil {
		return err
	}
	if hasOps {
		return ErrInUseOperations
	}
	// 3. Refuse if other plugins depend on this plugin.
	stateFilter := "p.state='enabled'"
	if checkDisabledDependents {
		stateFilter = "p.state<>'uninstalled'"
	}
	var hasDep bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT FROM plugins p JOIN plugin_versions pv ON pv.plugin_id=p.plugin_id
 AND pv.version=coalesce(p.active_version,(SELECT version FROM plugin_versions WHERE plugin_id=p.plugin_id AND removed_at IS NULL ORDER BY installed_at DESC LIMIT 1))
 WHERE p.plugin_id<>$1 AND `+stateFilter+` AND pv.manifest->'dependencies' ? $1)`, pluginID).Scan(&hasDep); err != nil {
		return err
	}
	if hasDep {
		return ErrHasDependents
	}
	return nil
}

// Disable transitions enabled -> draining -> disabled after checking active
// instance/operation/dependent protections and invoking onDisable.
func (h *Host) Disable(ctx context.Context, actor, pluginID string) error {
	if !pluginIDPattern.MatchString(pluginID) {
		return ErrInvalidInput
	}
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state, activeVer string
	err = tx.QueryRowContext(ctx, `SELECT state,coalesce(active_version,'') FROM plugins WHERE plugin_id=$1 FOR UPDATE`, pluginID).Scan(&state, &activeVer)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	if state != "enabled" {
		return ErrConflict
	}
	if err = checkPluginInUse(ctx, tx, pluginID, false); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE plugins SET state='draining',version=version+1,updated_at=clock_timestamp() WHERE plugin_id=$1`, pluginID); err != nil {
		return err
	}
	mod, modErr := h.loadModuleForCall(ctx, tx, pluginID, activeVer)
	if err = tx.Commit(); err != nil {
		return err
	}

	// Wait briefly for in-flight invocations to drain.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var inflight int
		if h.DB.QueryRowContext(ctx, "SELECT in_flight FROM plugins WHERE plugin_id=$1", pluginID).Scan(&inflight) == nil && inflight == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if modErr == nil && mod.manifest.Kind != "theme" {
		_, _ = h.invokeAndRecord(ctx, mod, "onDisable", map[string]any{}, []string{"settings.read"}, false, 3*time.Second)
	}

	ftx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer ftx.Rollback()
	if _, err = ftx.ExecContext(ctx, `UPDATE plugins SET state='disabled',version=version+1,updated_at=clock_timestamp() WHERE plugin_id=$1`, pluginID); err != nil {
		return err
	}
	if _, err = ftx.ExecContext(ctx, `UPDATE plugin_grants SET revoked_at=clock_timestamp(),revoked_by=$2
 WHERE plugin_id=$1 AND revoked_at IS NULL`, pluginID, actor); err != nil {
		return err
	}
	return ftx.Commit()
}

// EmergencyIsolate immediately blocks all execution and revokes grants.
func (h *Host) EmergencyIsolate(ctx context.Context, tx *sql.Tx, actor, pluginID string) error {
	if !pluginIDPattern.MatchString(pluginID) {
		return ErrInvalidInput
	}
	r, err := tx.ExecContext(ctx, `UPDATE plugins SET state='isolated',circuit_open_until=clock_timestamp()+interval '24 hours',
 last_error='emergency_isolated',last_error_at=clock_timestamp(),version=version+1,updated_at=clock_timestamp()
 WHERE plugin_id=$1 AND state<>'uninstalled'`, pluginID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrMissing
	}
	_, err = tx.ExecContext(ctx, `UPDATE plugin_grants SET revoked_at=clock_timestamp(),revoked_by=$2
 WHERE plugin_id=$1 AND revoked_at IS NULL`, pluginID, actor)
	return err
}

// Upgrade backs up KV/settings, compares capability diffs, runs migrateSettings
// + validateSettings + healthCheck on the new version, and atomically switches
// active_version. On ANY failure, KV is restored and the old version stays active.
func (h *Host) Upgrade(ctx context.Context, actor, pluginID, targetVersion string, approveCaps []string) error {
	if !pluginIDPattern.MatchString(pluginID) || targetVersion == "" {
		return ErrInvalidInput
	}
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state, oldVer string
	err = tx.QueryRowContext(ctx, `SELECT state,coalesce(active_version,'') FROM plugins WHERE plugin_id=$1 FOR UPDATE`, pluginID).Scan(&state, &oldVer)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	if state != "enabled" || oldVer == "" || oldVer == targetVersion {
		return ErrConflict
	}
	oldGrants, err := loadActiveGrants(ctx, tx, pluginID, oldVer, "site")
	if err != nil {
		return err
	}
	newMod, err := h.loadModuleForCall(ctx, tx, pluginID, targetVersion)
	if err != nil {
		return err
	}

	// Compare capability differences; any added capability requires explicit approval.
	if err = checkRelease(ctx, tx, newMod.manifest, newMod.keyID, false); err != nil {
		return err
	}
	if newMod.manifest.Kind == "theme" {
		var boundAreas []string
		if err = tx.QueryRowContext(ctx, `SELECT ARRAY(SELECT audience FROM theme_bindings WHERE plugin_id=$1)`, pluginID).Scan(pq.Array(&boundAreas)); err != nil {
			return err
		}
		supported := EffectiveThemeAreas(newMod.manifest, newMod.theme)
		for _, a := range boundAreas {
			if !slices.Contains(supported, a) {
				return ErrThemeAreaUnsupported
			}
		}
	}
	added, removed := diffCapabilities(oldGrants, newMod.manifest.Capabilities)
	unapproved := []string{}
	for _, c := range added {
		if !slices.Contains(approveCaps, c) {
			unapproved = append(unapproved, c)
		}
	}
	if len(unapproved) > 0 {
		return CapabilityApprovalError{Added: unapproved, Removed: removed}
	}

	// Verify target dependencies against enabled plugins.
	for depID, depRange := range newMod.manifest.Dependencies {
		var depState, depVer string
		err = tx.QueryRowContext(ctx, `SELECT state,coalesce(active_version,'') FROM plugins WHERE plugin_id=$1`, depID).Scan(&depState, &depVer)
		if err != nil || depState != "enabled" {
			return ErrDependencyRejected
		}
		sv, err := ParseSemver(depVer)
		if err != nil {
			return ErrDependencyRejected
		}
		if ok, err := SatisfiesRange(sv, depRange); err != nil || !ok {
			return ErrDependencyRejected
		}
	}

	// Snapshot private KV before executing migration on the new version.
	backupID, err := backupKV(ctx, tx, pluginID, oldVer, targetVersion)
	if err != nil {
		return err
	}
	// Prepare grants preview for the new version's migration/health calls.
	nextGrants := []string{}
	for _, c := range newMod.manifest.Capabilities {
		if slices.Contains(oldGrants, c) || slices.Contains(approveCaps, c) {
			nextGrants = append(nextGrants, c)
		}
	}
	newMod.grants = nextGrants
	if err = tx.Commit(); err != nil {
		return err
	}

	rollbackUpgrade := func(reason string) error {
		rtx, rerr := h.DB.BeginTx(ctx, nil)
		if rerr == nil {
			_ = restoreKV(ctx, rtx, pluginID, backupID)
			_, _ = rtx.ExecContext(ctx, `UPDATE plugins SET last_error=$2,last_error_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE plugin_id=$1`, pluginID, "upgrade_rollback: "+reason)
			_ = rtx.Commit()
		}
		h.Sandbox.ResetCircuit(pluginID)
		return ErrUpgradeFailed
	}

	migratedVals := newMod.settingsVals
	if newMod.manifest.Kind != "theme" {
		// Copy settings for migrateSettings call.
		copyVals := map[string]any{}
		for k, v := range newMod.settingsVals {
			copyVals[k] = v
		}
		migRes, err := h.invokeAndRecord(ctx, newMod, "migrateSettings", map[string]any{
			"fromVersion": oldVer, "toVersion": targetVersion, "values": copyVals,
		}, []string{"settings.read", "kv.own"}, false, 5*time.Second)
		if err != nil {
			return rollbackUpgrade("migrateSettings failed")
		}
		var mr sdkv1.LifecycleResult
		if json.Unmarshal(migRes.Raw, &mr) != nil || !mr.OK {
			return rollbackUpgrade("migrateSettings rejected: " + mr.Error)
		}
		if len(mr.Values) > 0 {
			for k, v := range mr.Values {
				copyVals[k] = v
			}
			migratedVals = copyVals
		}
		// Validate migrated values against new version's schema (if present).
		if newMod.settingsSchema != nil {
			rtx, err := h.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				return rollbackUpgrade("settings check unavailable")
			}
			endpoints, err := loadEnabledEndpoints(ctx, rtx)
			rtx.Rollback()
			if err != nil {
				return rollbackUpgrade("endpoint check unavailable")
			}
			cleanMigrated, _, _, verr := ValidateSettingsValues(newMod.settingsSchema, migratedVals, newMod.secretRefs, endpoints)
			if verr != nil {
				return rollbackUpgrade("migrated settings invalid: " + verr.Error())
			}
			migratedVals = cleanMigrated
		}
		newMod.settingsVals = migratedVals

		valRes, err := h.invokeAndRecord(ctx, newMod, "validateSettings", migratedVals, []string{"settings.read"}, false, 5*time.Second)
		if err != nil {
			return rollbackUpgrade("validateSettings failed")
		}
		var vr sdkv1.LifecycleResult
		if json.Unmarshal(valRes.Raw, &vr) != nil || !vr.OK {
			return rollbackUpgrade("validateSettings rejected")
		}
		hcRes, err := h.invokeAndRecord(ctx, newMod, "healthCheck", map[string]any{"readOnly": true}, []string{"settings.read"}, false, 5*time.Second)
		if err != nil {
			return rollbackUpgrade("healthCheck failed")
		}
		var hr sdkv1.LifecycleResult
		if json.Unmarshal(hcRes.Raw, &hr) != nil || !hr.OK {
			return rollbackUpgrade("healthCheck rejected")
		}
	}

	// Atomically switch active_version, grants and migrated settings revision.
	stx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return rollbackUpgrade("commit transaction error")
	}
	defer stx.Rollback()
	if err = checkRelease(ctx, stx, newMod.manifest, newMod.keyID, true); err != nil {
		stx.Rollback()
		rollbackUpgrade("release revoked")
		return err
	}
	var currentActive string
	if err = stx.QueryRowContext(ctx, `SELECT coalesce(active_version,'') FROM plugins WHERE plugin_id=$1 AND state='enabled' FOR UPDATE`, pluginID).Scan(&currentActive); err != nil || currentActive != oldVer {
		stx.Rollback()
		return rollbackUpgrade("concurrent state change")
	}
	grants, err := loadActiveGrants(ctx, stx, pluginID, oldVer, "site")
	if err != nil || !slices.Equal(grants, oldGrants) {
		stx.Rollback()
		return rollbackUpgrade("concurrent grant change")
	}
	var revision int
	if err = stx.QueryRowContext(ctx, `SELECT coalesce(max(revision),0) FROM plugin_settings WHERE plugin_id=$1 AND scope='site'`, pluginID).Scan(&revision); err != nil || revision != newMod.settingsRev {
		stx.Rollback()
		return rollbackUpgrade("concurrent settings change")
	}
	if newMod.settingsSchema != nil {
		vJSON, _ := json.Marshal(migratedVals)
		sJSON, _ := json.Marshal(newMod.secretRefs)
		sVer := newMod.settingsVersion
		if sVer < 1 {
			sVer = 1
		}
		if _, err = stx.ExecContext(ctx, `INSERT INTO plugin_settings(plugin_id,scope,schema_version,revision,values,secret_refs,updated_by)
 SELECT $1,'site',$2,coalesce(max(revision),0)+1,$3::jsonb,$4::jsonb,$5 FROM plugin_settings WHERE plugin_id=$1 AND scope='site'`,
			pluginID, sVer, string(vJSON), string(sJSON), actor); err != nil {
			stx.Rollback()
			return rollbackUpgrade("settings commit failed")
		}
	}
	for _, capName := range nextGrants {
		if _, err = stx.ExecContext(ctx, `INSERT INTO plugin_grants(plugin_id,version,capability,scope,granted_by)
 VALUES($1,$2,$3,'site',$4) ON CONFLICT DO NOTHING`, pluginID, targetVersion, capName, actor); err != nil {
			stx.Rollback()
			return rollbackUpgrade("grants commit failed")
		}
	}
	if _, err = stx.ExecContext(ctx, `UPDATE plugins SET active_version=$2,name=$3,license=$4,consecutive_failures=0,circuit_open_until=NULL,
 last_error='',version=version+1,updated_at=clock_timestamp() WHERE plugin_id=$1`, pluginID, targetVersion, newMod.manifest.Name, newMod.manifest.License); err != nil {
		stx.Rollback()
		return rollbackUpgrade("version switch failed")
	}
	if err = stx.Commit(); err != nil {
		return rollbackUpgrade("commit failed")
	}
	h.Sandbox.ResetCircuit(pluginID)
	return nil
}

// Uninstall removes package files and marks versions removed after checking
// active instance, operation and dependent protections. Settings history is
// preserved; private KV and unreferenced secrets are cleared only when purgeData=true.
func (h *Host) Uninstall(ctx context.Context, tx *sql.Tx, actor, pluginID string, purgeData bool) error {
	if !pluginIDPattern.MatchString(pluginID) {
		return ErrInvalidInput
	}
	var state string
	err := tx.QueryRowContext(ctx, `SELECT state FROM plugins WHERE plugin_id=$1 FOR UPDATE`, pluginID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	if state == "enabled" || state == "draining" || state == "uninstalled" {
		return ErrConflict
	}
	if err = checkPluginInUse(ctx, tx, pluginID, true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE plugins SET state='uninstalled',active_version=NULL,version=version+1,updated_at=clock_timestamp() WHERE plugin_id=$1`, pluginID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE plugin_versions SET removed_at=clock_timestamp() WHERE plugin_id=$1 AND removed_at IS NULL`, pluginID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE plugin_grants SET revoked_at=clock_timestamp(),revoked_by=$2 WHERE plugin_id=$1 AND revoked_at IS NULL`, pluginID, actor); err != nil {
		return err
	}
	if purgeData {
		if _, err = tx.ExecContext(ctx, `DELETE FROM plugin_kv WHERE plugin_id=$1`, pluginID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM secrets WHERE scope LIKE $1`, "plugin:"+pluginID+":%"); err != nil {
			return err
		}
	}
	if h.DataDir != "" {
		_ = os.RemoveAll(filepath.Join(h.DataDir, "plugins", pluginID))
	}
	return nil
}
