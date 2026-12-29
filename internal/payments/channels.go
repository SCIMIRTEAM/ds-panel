package payments

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/install"
	"github.com/lib/pq"
)

var (
	channelPluginPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	accountRefPattern    = regexp.MustCompile(`^[a-zA-Z0-9._:@-]{1,128}$`)
)

// Engine coordinates external payment channels, checkout attempts, signed
// machine callbacks, active queries, suspense accounting and refunds.
type Engine struct {
	DB          *sql.DB
	Vault       install.Vault
	SiteID      string
	Currency    string
	Environment string
	Registry    Registry
}

type ChannelInput struct {
	ID             string         `json:"id"`
	PluginID       string         `json:"pluginId"`
	AccountRef     string         `json:"accountRef"`
	Name           string         `json:"name"`
	Status         string         `json:"status"`
	SigningSecret  string         `json:"signingSecret"`
	GenerateSecret bool           `json:"generateSecret"`
	Config         map[string]any `json:"config"`
	Version        int64          `json:"version"`
}

type ChannelView struct {
	ID               string         `json:"id"`
	PluginID         string         `json:"pluginId"`
	AccountRef       string         `json:"accountRef"`
	Name             string         `json:"name"`
	Status           string         `json:"status"`
	SecretConfigured bool           `json:"secretConfigured"`
	SecretRotatedAt  *time.Time     `json:"secretRotatedAt,omitempty"`
	Config           map[string]any `json:"config,omitempty"`
	Version          int64          `json:"version"`
	CreatedAt        time.Time      `json:"createdAt"`
	UpdatedAt        time.Time      `json:"updatedAt"`
}

type PublicChannelView struct {
	ID       string `json:"id"`
	PluginID string `json:"pluginId"`
	Name     string `json:"name"`
}

type channelRecord struct {
	id         string
	pluginID   string
	accountRef string
	name       string
	status     string
	secretRef  sql.NullString
	config     map[string]any
	version    int64
}

func sanitizeChannelConfig(cfg map[string]any) (map[string]any, error) {
	out := map[string]any{}
	if cfg == nil {
		return out, nil
	}
	for k, v := range cfg {
		switch k {
		case "refundMode":
			s, ok := v.(string)
			if !ok || (s != "immediate" && s != "pending" && s != "failed") {
				return nil, access.Problem{Status: 422, Code: "invalid_channel"}
			}
			out[k] = s
		default:
			return nil, access.Problem{Status: 422, Code: "invalid_channel"}
		}
	}
	return out, nil
}

func (e *Engine) sealChannelSecret(ctx context.Context, tx *sql.Tx, channelID string, existingRef sql.NullString, rawSecret []byte) (string, error) {
	scope := "payment_channel:" + channelID
	nonce, cipher, err := e.Vault.SealSecret(scope, rawSecret)
	if err != nil {
		return "", err
	}
	if existingRef.Valid {
		_, err = tx.ExecContext(ctx, `UPDATE secrets SET key_id=gen_random_uuid(),nonce=$2,ciphertext=$3,rotated_at=clock_timestamp()
 WHERE id=$1 AND scope=$4`, existingRef.String, nonce, cipher, scope)
		return existingRef.String, err
	}
	var id string
	err = tx.QueryRowContext(ctx, `INSERT INTO secrets(scope,key_id,nonce,ciphertext,rotated_at)
 VALUES($1,gen_random_uuid(),$2,$3,clock_timestamp()) RETURNING id`, scope, nonce, cipher).Scan(&id)
	return id, err
}

func (e *Engine) openChannelSecret(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, channelID, secretRef string) ([]byte, error) {
	if secretRef == "" {
		return nil, ErrChannelSecretMissing
	}
	var nonce, cipher []byte
	err := q.QueryRowContext(ctx, `SELECT nonce,ciphertext FROM secrets WHERE id=$1 AND scope=$2`,
		secretRef, "payment_channel:"+channelID).Scan(&nonce, &cipher)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChannelSecretMissing
	}
	if err != nil {
		return nil, err
	}
	return e.Vault.OpenSecret("payment_channel:"+channelID, nonce, cipher)
}

func generateRandomSecret() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return []byte(base64.RawURLEncoding.EncodeToString(b)), nil
}

// SaveChannel creates or updates a payment channel with Vault-encrypted signing
// secret storage. Demo channels are strictly rejected outside demo mode.
func (e *Engine) SaveChannel(ctx context.Context, tx *sql.Tx, in ChannelInput) (ChannelView, error) {
	name := strings.TrimSpace(in.Name)
	status := strings.TrimSpace(in.Status)
	if status == "" {
		status = "disabled"
	}
	if len(name) == 0 || len(name) > 64 || strings.ContainsRune(name, 0) || (status != "enabled" && status != "disabled") {
		return ChannelView{}, access.Problem{Status: 422, Code: "invalid_channel"}
	}
	cfg, err := sanitizeChannelConfig(in.Config)
	if err != nil {
		return ChannelView{}, err
	}
	cfgRaw, err := json.Marshal(cfg)
	if err != nil {
		return ChannelView{}, err
	}

	var secretBytes []byte
	if in.GenerateSecret {
		secretBytes, err = generateRandomSecret()
		if err != nil {
			return ChannelView{}, err
		}
	} else if s := strings.TrimSpace(in.SigningSecret); s != "" {
		if len(s) < 16 || len(s) > 256 || strings.ContainsRune(s, 0) {
			return ChannelView{}, access.Problem{Status: 422, Code: "invalid_channel"}
		}
		secretBytes = []byte(s)
	}
	defer clear(secretBytes)

	if in.ID == "" {
		pluginID := strings.TrimSpace(in.PluginID)
		accountRef := strings.TrimSpace(in.AccountRef)
		if !channelPluginPattern.MatchString(pluginID) || !accountRefPattern.MatchString(accountRef) {
			return ChannelView{}, access.Problem{Status: 422, Code: "invalid_channel"}
		}
		if isDemoPlugin(pluginID) {
			if e.Environment != "demo" {
				return ChannelView{}, ErrDemoForbidden
			}
		} else {
			if _, err := e.Registry.Get(pluginID); err != nil {
				return ChannelView{}, access.Problem{Status: 422, Code: "invalid_channel"}
			}
		}
		if status == "enabled" && len(secretBytes) == 0 {
			return ChannelView{}, ErrChannelSecretMissing
		}
		var id string
		err = tx.QueryRowContext(ctx, `INSERT INTO payment_channels(plugin_id,account_ref,name,status,config)
 VALUES($1,$2,$3,$4,$5::jsonb) RETURNING id`, pluginID, accountRef, name, status, string(cfgRaw)).Scan(&id)
		if err != nil {
			var p *pq.Error
			if errors.As(err, &p) {
				if p.Code == "23505" {
					return ChannelView{}, access.Problem{Status: 409, Code: "channel_conflict"}
				}
				if p.Code == "23514" && strings.Contains(p.Message, "demo payment channel") {
					return ChannelView{}, ErrDemoForbidden
				}
			}
			return ChannelView{}, err
		}
		if len(secretBytes) > 0 {
			secID, err := e.sealChannelSecret(ctx, tx, id, sql.NullString{}, secretBytes)
			if err != nil {
				return ChannelView{}, err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE payment_channels SET secret_ref=$2,secret_rotated_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`, id, secID); err != nil {
				return ChannelView{}, err
			}
		}
		return e.getChannelView(ctx, tx, id)
	}

	if !catalog.ValidID(in.ID) || in.Version < 1 {
		return ChannelView{}, access.Problem{Status: 422, Code: "invalid_channel"}
	}
	var cur channelRecord
	err = tx.QueryRowContext(ctx, `SELECT id,plugin_id,account_ref,name,status,secret_ref,version
 FROM payment_channels WHERE id=$1 FOR UPDATE`, in.ID).Scan(
		&cur.id, &cur.pluginID, &cur.accountRef, &cur.name, &cur.status, &cur.secretRef, &cur.version,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ChannelView{}, missing
	}
	if err != nil {
		return ChannelView{}, err
	}
	if cur.version != in.Version {
		return ChannelView{}, access.Problem{Status: 409, Code: "channel_conflict"}
	}
	if isDemoPlugin(cur.pluginID) && e.Environment != "demo" {
		return ChannelView{}, ErrDemoForbidden
	}

	nextSecretRef := cur.secretRef
	rotated := false
	if len(secretBytes) > 0 {
		secID, err := e.sealChannelSecret(ctx, tx, cur.id, cur.secretRef, secretBytes)
		if err != nil {
			return ChannelView{}, err
		}
		nextSecretRef = sql.NullString{String: secID, Valid: true}
		rotated = true
	}
	if status == "enabled" && !nextSecretRef.Valid {
		return ChannelView{}, ErrChannelSecretMissing
	}
	if rotated {
		_, err = tx.ExecContext(ctx, `UPDATE payment_channels
 SET name=$2,status=$3,config=$4::jsonb,secret_ref=$5,secret_rotated_at=clock_timestamp(),version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND version=$6`, cur.id, name, status, string(cfgRaw), nextSecretRef.String, in.Version)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE payment_channels
 SET name=$2,status=$3,config=$4::jsonb,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND version=$5`, cur.id, name, status, string(cfgRaw), in.Version)
	}
	if err != nil {
		return ChannelView{}, err
	}
	return e.getChannelView(ctx, tx, cur.id)
}

func (e *Engine) getChannelView(ctx context.Context, tx *sql.Tx, id string) (ChannelView, error) {
	var v ChannelView
	var secRef sql.NullString
	var rot sql.NullTime
	var cfgRaw []byte
	err := tx.QueryRowContext(ctx, `SELECT id,plugin_id,account_ref,name,status,secret_ref,secret_rotated_at,config,version,created_at,updated_at
 FROM payment_channels WHERE id=$1`, id).Scan(
		&v.ID, &v.PluginID, &v.AccountRef, &v.Name, &v.Status, &secRef, &rot, &cfgRaw, &v.Version, &v.CreatedAt, &v.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return v, missing
	}
	if err != nil {
		return v, err
	}
	v.SecretConfigured = secRef.Valid
	if rot.Valid {
		t := rot.Time.UTC()
		v.SecretRotatedAt = &t
	}
	v.CreatedAt, v.UpdatedAt = v.CreatedAt.UTC(), v.UpdatedAt.UTC()
	v.Config = map[string]any{}
	_ = json.Unmarshal(cfgRaw, &v.Config)
	return v, nil
}

func (e *Engine) ListChannels(ctx context.Context, tx *sql.Tx) ([]ChannelView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,plugin_id,account_ref,name,status,secret_ref,secret_rotated_at,config,version,created_at,updated_at
 FROM payment_channels ORDER BY created_at DESC,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChannelView{}
	for rows.Next() {
		var v ChannelView
		var secRef sql.NullString
		var rot sql.NullTime
		var cfgRaw []byte
		if err = rows.Scan(&v.ID, &v.PluginID, &v.AccountRef, &v.Name, &v.Status, &secRef, &rot, &cfgRaw, &v.Version, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, err
		}
		v.SecretConfigured = secRef.Valid
		if rot.Valid {
			t := rot.Time.UTC()
			v.SecretRotatedAt = &t
		}
		v.CreatedAt, v.UpdatedAt = v.CreatedAt.UTC(), v.UpdatedAt.UTC()
		v.Config = map[string]any{}
		_ = json.Unmarshal(cfgRaw, &v.Config)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (e *Engine) ListPublicChannels(ctx context.Context, tx *sql.Tx) ([]PublicChannelView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,plugin_id,name FROM payment_channels
 WHERE status='enabled' AND secret_ref IS NOT NULL ORDER BY created_at ASC,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicChannelView{}
	for rows.Next() {
		var v PublicChannelView
		if err = rows.Scan(&v.ID, &v.PluginID, &v.Name); err != nil {
			return nil, err
		}
		if isDemoPlugin(v.PluginID) && e.Environment != "demo" {
			continue
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (e *Engine) loadChannelWithSecret(ctx context.Context, channelID string) (channelRecord, []byte, error) {
	if !catalog.ValidID(channelID) {
		return channelRecord{}, nil, missing
	}
	tx, err := e.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return channelRecord{}, nil, err
	}
	defer tx.Rollback()
	var ch channelRecord
	var cfgRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT id,plugin_id,account_ref,name,status,secret_ref,config,version
 FROM payment_channels WHERE id=$1`, channelID).Scan(
		&ch.id, &ch.pluginID, &ch.accountRef, &ch.name, &ch.status, &ch.secretRef, &cfgRaw, &ch.version,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return channelRecord{}, nil, missing
	}
	if err != nil {
		return channelRecord{}, nil, err
	}
	ch.config = map[string]any{}
	_ = json.Unmarshal(cfgRaw, &ch.config)
	if !ch.secretRef.Valid {
		return ch, nil, ErrChannelSecretMissing
	}
	secret, err := e.openChannelSecret(ctx, tx, ch.id, ch.secretRef.String)
	if err != nil {
		return channelRecord{}, nil, err
	}
	return ch, secret, nil
}
