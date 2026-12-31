// Package catalog resolves product revisions within the caller's transaction.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ds-panel/internal/access"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
	"ds-panel/internal/upstream/mofang"
	"ds-panel/internal/upstream/rest"
	"github.com/lib/pq"
)

type Store struct {
	Tx          *sql.Tx
	Currency    string
	Environment string
	Vault       install.Vault
}
type Schema map[string][]string
type ProductInput struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	SKU     string `json:"sku"`
	Name    string `json:"name"`
	Options Schema `json:"optionsSchema"`
	Limit   int    `json:"purchaseLimit"`
}

// PublicSpecs explicitly excludes provider IDs, costs and private metadata.
type PublicSpecs struct {
	CPU           int    `json:"cpu"`
	MemoryMB      int    `json:"memoryMB"`
	DiskGB        int    `json:"diskGB"`
	BandwidthMbps int    `json:"bandwidthMbps"`
	IPCount       int    `json:"ipCount"`
	Region        string `json:"region,omitempty"`
}

type Product struct {
	Specs       *PublicSpecs          `json:"specs,omitempty"`
	Group       string                `json:"group,omitempty"`
	SoldOut     bool                  `json:"soldOut,omitempty"`
	CostChanged bool                  `json:"costChanged,omitempty"`
	Source      *upstream.CatalogItem `json:"source,omitempty"`
	ProductInput
	Status   string    `json:"status"`
	Prices   []Price   `json:"prices"`
	Mappings []Mapping `json:"mappings,omitempty"`
}
type Price struct {
	Cycle     string    `json:"cycle"`
	Currency  string    `json:"currency"`
	Amount    int64     `json:"amountMinor,string"`
	Renew     int64     `json:"renewMinor,string"`
	Revision  int       `json:"revision"`
	ValidFrom time.Time `json:"validFrom"`
}
type PriceInput struct {
	ProductID string     `json:"productId"`
	Cycle     string     `json:"cycle"`
	Amount    string     `json:"amountMinor"`
	Renew     string     `json:"renewMinor"`
	Currency  string     `json:"currency"`
	ValidFrom *time.Time `json:"validFrom"`
}
type MappingInput struct {
	ProductID string            `json:"productId"`
	AccountID string            `json:"accountId"`
	RemoteSKU string            `json:"remoteSku"`
	OptionMap map[string]string `json:"optionMap"`
}
type Mapping struct {
	MappingInput
	Revision int `json:"revision"`
}
type Account struct {
	mofang.Config
	// Distinguish an omitted gateway on edit from explicitly restoring the default.
	GatewayInput    *string      `json:"gateway,omitempty"`
	OperatePassword string       `json:"operatePassword,omitempty"`
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	PluginID        string       `json:"pluginId,omitempty"`
	Status          string       `json:"status"`
	SyncMinutes     int          `json:"syncMinutes,omitempty"`
	Version         int64        `json:"version"`
	EndpointID      string       `json:"endpointId,omitempty"`
	APISecret       string       `json:"apiSecret,omitempty"`
	Mock            *mock.Config `json:"mock,omitempty"`
	Rest            *rest.Config `json:"rest,omitempty"`
}

// Account also appears in the product list. Credential fields are write-only.
func (a Account) MarshalJSON() ([]byte, error) {
	type view Account
	a.APISecret, a.OperatePassword = "", ""
	return json.Marshal(view(a))
}

type Transition struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Status  string `json:"status"`
}

var (
	ValidID     = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$").MatchString
	sku         = regexp.MustCompile("^[A-Z0-9][A-Z0-9._-]{0,47}$")
	invalid     = access.Problem{Status: 422, Code: "invalid_catalog"}
	conflict    = access.Problem{Status: 409, Code: "catalog_conflict"}
	Unavailable = access.Problem{Status: 409, Code: "product_unavailable"}
)

func text(s string, n int) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= n && strings.IndexFunc(s, unicode.IsControl) == -1
}
func label(s string) bool {
	return text(s, 40) && s != "__proto__" && s != "constructor" && s != "prototype"
}
func (s Schema) valid() bool {
	if s == nil || len(s) > 12 {
		return false
	}
	for k, options := range s {
		if !label(k) || len(options) == 0 || len(options) > 24 {
			return false
		}
		for i, v := range options {
			if !text(v, 64) || slices.Contains(options[:i], v) {
				return false
			}
		}
	}
	return true
}
func (s Schema) allows(selected map[string]string) bool {
	if selected == nil || len(selected) != len(s) {
		return false
	}
	for k, options := range s {
		if !slices.Contains(options, selected[k]) {
			return false
		}
	}
	return true
}

// An omitted key is passed through unchanged. Two local keys cannot
// resolve to the same upstream option.
func (s Schema) compatible(m map[string]string) bool {
	if m == nil {
		return false
	}
	for key, value := range m {
		if s[key] == nil || !label(value) {
			return false
		}
	}
	seen := map[string]bool{}
	for k := range s {
		v := m[k]
		if v == "" {
			v = k
		}
		if seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}
func cycle(s string) bool { return s == "month" || s == "quarter" || s == "year" }
func minor(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 0 && strconv.FormatInt(n, 10) == s
}
func mutationError(err error) error {
	var p *pq.Error
	if errors.Is(err, sql.ErrNoRows) || errors.As(err, &p) && p.Code == "23505" {
		return conflict
	}
	return err
}
func (s Store) Save(ctx context.Context, in ProductInput) (string, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.SKU = strings.TrimSpace(strings.ToUpper(in.SKU))
	if !sku.MatchString(in.SKU) || !text(in.Name, 96) || in.Limit < 0 || in.Limit > 1000000 || !in.Options.valid() {
		return "", invalid
	}
	raw, err := json.Marshal(in.Options)
	if err != nil {
		return "", err
	}
	var id string
	switch {
	case in.ID == "" && in.Version == 0:
		err = s.Tx.QueryRowContext(ctx, `INSERT INTO products(sku,name,options_schema,purchase_limit) VALUES($1,$2,$3,$4) RETURNING id`, in.SKU, in.Name, string(raw), in.Limit).Scan(&id)
	case ValidID(in.ID) && in.Version > 0:
		// Changes to the option contract require a fresh publication check.
		err = s.Tx.QueryRowContext(ctx, `UPDATE products SET sku=$1,name=$2,options_schema=$3,purchase_limit=$4,version=version+1,
 status=CASE WHEN status='published' AND options_schema<>$3::jsonb THEN 'offline' ELSE status END
 WHERE id=$5 AND version=$6 AND status<>'archived' RETURNING id`, in.SKU, in.Name, string(raw), in.Limit, in.ID, in.Version).Scan(&id)
	default:
		return "", invalid
	}
	return id, mutationError(err)
}
func (s Store) SaveAccount(ctx context.Context, in Account) (string, error) {
	if !text(in.Name, 64) || (in.Status != "enabled" && in.Status != "disabled") {
		return "", invalid
	}
	if in.PluginID == "" {
		in.PluginID = "placeholder"
	}
	if in.PluginID != "placeholder" && in.PluginID != "mock" && in.PluginID != rest.PluginID && !mofang.Builtin(in.PluginID) {
		var validPlugin bool
		if err := s.Tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM plugins WHERE plugin_id=$1 AND kind='upstream' AND state='enabled')`, in.PluginID).Scan(&validPlugin); err != nil {
			return "", err
		}
		if !validPlugin {
			return "", invalid
		}
	}
	if in.SyncMinutes == 0 {
		in.SyncMinutes = 15
	}
	if in.SyncMinutes < 5 || in.SyncMinutes > 1440 {
		return "", invalid
	}
	if in.PluginID == "mock" {
		var demo bool
		if err := s.Tx.QueryRowContext(ctx, "SELECT environment='demo' FROM installation WHERE singleton").Scan(&demo); err != nil {
			return "", err
		}
		if !demo || (s.Environment != "" && s.Environment != "demo") {
			return "", access.Problem{Status: 403, Code: "mock_forbidden"}
		}
		if in.Mock != nil && ((in.Mock.Mode != "" && !mock.ValidMode(in.Mock.Mode)) || in.Mock.DelaySeconds < 0 || in.Mock.DelaySeconds > 3600) {
			return "", invalid
		}
	} else if in.Mock != nil {
		return "", invalid
	}

	if in.GatewayInput != nil {
		in.Config.Gateway = *in.GatewayInput
	} else if in.PluginID == mofang.V10 && ValidID(in.ID) && in.Config.Gateway == "" {
		if err := s.Tx.QueryRowContext(ctx, "SELECT coalesce(config->>'gateway','') FROM upstream_accounts WHERE id=$1 AND plugin_id=$2", in.ID, in.PluginID).Scan(&in.Config.Gateway); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	if (!mofang.Builtin(in.PluginID) && in.Config != (mofang.Config{})) || (in.PluginID != mofang.V10 && in.OperatePassword != "") {
		return "", invalid
	}
	for _, value := range []string{in.APISecret, in.OperatePassword} {
		if len(value) > 512 || strings.ContainsAny(value, "\r\n\x00") {
			return "", invalid
		}
	}
	var cfgRaw []byte
	var epID sql.NullString
	if in.PluginID == rest.PluginID || mofang.Builtin(in.PluginID) {
		in.EndpointID = strings.TrimSpace(in.EndpointID)
		if in.EndpointID == "" {
			return "", invalid
		}
		var ep platform.EndpointPolicy
		err := s.Tx.QueryRowContext(ctx, `SELECT id,base_url,status,allow_local FROM authorized_endpoints WHERE id=$1`, in.EndpointID).Scan(
			&ep.ID, &ep.BaseURL, &ep.Status, &ep.AllowLocal,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return "", access.Problem{Status: 422, Code: "endpoint_unauthorized"}
		}
		if err != nil {
			return "", err
		}
		env := s.Environment
		if env == "" {
			_ = s.Tx.QueryRowContext(ctx, "SELECT environment FROM installation WHERE singleton").Scan(&env)
		}
		if _, err := platform.ValidateEndpointPolicy(ep, env); err != nil {
			if errors.Is(err, platform.ErrLocalForbidden) {
				return "", access.Problem{Status: 403, Code: "local_endpoint_forbidden"}
			}
			if errors.Is(err, platform.ErrEndpointDisabled) {
				return "", access.Problem{Status: 409, Code: "endpoint_disabled"}
			}
			return "", access.Problem{Status: 422, Code: "endpoint_ssrf_blocked"}
		}
		epID = sql.NullString{String: ep.ID, Valid: true}
		if mofang.Builtin(in.PluginID) {
			if in.Rest != nil || !in.Normalize(in.PluginID) {
				return "", invalid
			}
			cfgRaw, err = json.Marshal(in.Config)
			if err != nil {
				return "", err
			}
		} else {
			rc := rest.DefaultConfig()
			if in.Rest != nil {
				rc = *in.Rest
			}
			norm, err := rc.ValidateAndNormalize()
			if err != nil {
				return "", invalid
			}
			cfgRaw, err = json.Marshal(norm)
			if err != nil {
				return "", err
			}
		}
	} else {
		if in.Rest != nil || strings.TrimSpace(in.EndpointID) != "" || strings.TrimSpace(in.APISecret) != "" {
			return "", invalid
		}
		cfgRaw = []byte("{}")
	}

	secret, err := s.accountSecret(ctx, in)
	if err != nil {
		return "", err
	}
	defer clear(secret)
	var id string

	switch {
	case in.ID == "" && in.Version == 0:
		err = s.Tx.QueryRowContext(ctx, `INSERT INTO upstream_accounts(name,plugin_id,endpoint_id,config,status,sync_minutes)
 VALUES($1,$2,$3,$4::jsonb,$5,$6) RETURNING id`,
			in.Name, in.PluginID, epID, string(cfgRaw), in.Status, in.SyncMinutes).Scan(&id)
	case ValidID(in.ID) && in.Version > 0:
		err = s.Tx.QueryRowContext(ctx, `UPDATE upstream_accounts SET name=$1,plugin_id=$2,endpoint_id=$3,config=$4::jsonb,
 secret_ref=CASE WHEN $3::text IS NULL THEN NULL ELSE secret_ref END,
 secret_rotated_at=CASE WHEN $3::text IS NULL THEN NULL ELSE secret_rotated_at END,
 status=$5,sync_minutes=$6,version=version+1,updated_at=clock_timestamp()
 WHERE id=$7 AND version=$8 RETURNING id`, in.Name, in.PluginID, epID, string(cfgRaw), in.Status, in.SyncMinutes, in.ID, in.Version).Scan(&id)
	default:
		return "", invalid
	}
	if err != nil {
		var p *pq.Error
		if errors.As(err, &p) && p.Code == "23514" {
			if strings.Contains(p.Message, "mock") {
				return "", access.Problem{Status: 403, Code: "mock_forbidden"}
			}
			return "", conflict
		}
		return "", mutationError(err)
	}
	if len(secret) > 0 {
		scope := "upstream_account:" + id
		nonce, cipher, err := s.Vault.SealSecret(scope, secret)
		if err != nil {
			return "", err
		}
		var secID string
		if err = s.Tx.QueryRowContext(ctx, `INSERT INTO secrets(scope,key_id,nonce,ciphertext,rotated_at)
 VALUES($1,gen_random_uuid(),$2,$3,clock_timestamp())
 ON CONFLICT(scope) DO UPDATE SET key_id=excluded.key_id,nonce=excluded.nonce,ciphertext=excluded.ciphertext,rotated_at=excluded.rotated_at
 RETURNING id`, scope, nonce, cipher).Scan(&secID); err != nil {
			return "", err
		}
		if _, err = s.Tx.ExecContext(ctx, `UPDATE upstream_accounts SET secret_ref=$2,secret_rotated_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`, id, secID); err != nil {
			return "", err
		}
	}
	if in.PluginID == "mock" {
		if err := mock.EnsureAccount(ctx, s.Tx, id, in.Mock); err != nil {
			return "", err
		}
	}
	return id, nil
}

// Preserve blank fields and convert the Vault envelope on adapter changes.
// Never pass a serialized pair of credentials as a generic bearer token.
func (s Store) accountSecret(ctx context.Context, in Account) ([]byte, error) {
	var prev string
	var nonce, cipher []byte
	scope := "upstream_account:" + in.ID
	if ValidID(in.ID) {
		err := s.Tx.QueryRowContext(ctx, `SELECT a.plugin_id,s.nonce,s.ciphertext FROM upstream_accounts a
 LEFT JOIN secrets s ON s.id=a.secret_ref AND s.scope=$3 WHERE a.id=$1 AND a.version=$2 FOR UPDATE OF a`, in.ID, in.Version, scope).Scan(&prev, &nonce, &cipher)
		if err != nil {
			return nil, mutationError(err)
		}
	}
	api, op := in.APISecret, in.OperatePassword
	if in.PluginID == rest.PluginID || strings.TrimSpace(api) == "" {
		api = strings.TrimSpace(api)
	}
	if strings.TrimSpace(op) == "" {
		op = ""
	}
	if api == "" && op == "" && prev == in.PluginID && len(cipher) > 0 {
		return nil, nil
	}
	var c mofang.Credentials
	if len(cipher) > 0 && (api == "" || prev == mofang.V10 && in.PluginID == prev && op == "") {
		raw, err := s.Vault.OpenSecret(scope, nonce, cipher)
		if err != nil {
			return nil, err
		}
		defer clear(raw)
		if mofang.Builtin(prev) {
			if json.Unmarshal(raw, &c) != nil {
				return nil, invalid
			}
		} else {
			c.APISecret = string(raw)
		}
	}
	if api != "" {
		c.APISecret = api
	}
	if mofang.Builtin(in.PluginID) {
		if c.APISecret == "" {
			return nil, invalid
		}
		if op != "" || in.PluginID != mofang.V10 {
			c.OperatePassword = op
		}
		return json.Marshal(c)
	}
	if in.PluginID == rest.PluginID {
		return []byte(c.APISecret), nil
	}
	return nil, nil
}

// SavedCredentials decrypts the stored secret for read-only connection tests.
// It never writes to the database and requires the account plugin to match.
func (s Store) SavedCredentials(ctx context.Context, id, plugin string) (apiSecret, operatePassword string, err error) {
	if !ValidID(id) {
		return "", "", invalid
	}
	scope := "upstream_account:" + id
	var storedPlugin string
	var nonce, cipher []byte
	err = s.Tx.QueryRowContext(ctx, `SELECT a.plugin_id,s.nonce,s.ciphertext FROM upstream_accounts a
 JOIN secrets s ON s.id=a.secret_ref AND s.scope=$3 WHERE a.id=$1 AND a.plugin_id=$2`, id, plugin, scope).Scan(&storedPlugin, &nonce, &cipher)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	raw, err := s.Vault.OpenSecret(scope, nonce, cipher)
	if err != nil {
		return "", "", err
	}
	defer clear(raw)
	if mofang.Builtin(plugin) {
		var c mofang.Credentials
		if json.Unmarshal(raw, &c) != nil {
			return "", "", invalid
		}
		return c.APISecret, c.OperatePassword, nil
	}
	return string(raw), "", nil
}

type row interface{ Scan(...any) error }

func readProduct(r row) (Product, error) {
	var p Product
	var raw, source []byte
	err := r.Scan(&p.ID, &p.SKU, &p.Name, &raw, &p.Limit, &p.Version, &p.Status, &p.Group, &p.SoldOut, &p.CostChanged, &source)
	if err == nil && source != nil {
		err = json.Unmarshal(source, &p.Source)
	}
	if err == nil {
		err = json.Unmarshal(raw, &p.Options)
	}
	p.Prices = []Price{}
	return p, err
}

const fields = "id,sku,name,options_schema,purchase_limit,version,status,coalesce(group_name,''),sold_out,cost_changed,source_data"

func (s Store) lock(ctx context.Context, id string, write bool) (Product, error) {
	if !ValidID(id) {
		return Product{}, invalid
	}
	lock := " FOR SHARE"
	if write {
		lock = " FOR UPDATE"
	}
	p, err := readProduct(s.Tx.QueryRowContext(ctx, "SELECT "+fields+" FROM products WHERE id=$1"+lock, id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && (p.Status == "archived" || !write && (p.Status != "published" || p.SoldOut)) {
		return Product{}, Unavailable
	}
	return p, err
}
func (s Store) Transition(ctx context.Context, in Transition) (string, error) {
	p, err := s.lock(ctx, in.ID, true)
	if err != nil {
		return "", err
	}
	if p.Version != in.Version {
		return p.ID, conflict
	}
	switch in.Status {
	case "published":
		var priced bool
		err = s.Tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM product_prices WHERE product_id=$1 AND currency=$2 AND valid_from<=clock_timestamp())", p.ID, s.Currency).Scan(&priced)
		if err != nil {
			return p.ID, err
		}
		if !priced {
			return p.ID, access.Problem{Status: 409, Code: "price_required"}
		}
		if _, _, err = s.mapping(ctx, p); err != nil {
			return p.ID, err
		}
	case "offline":
		if p.Status != "published" {
			return p.ID, conflict
		}
	case "archived":
	default:
		return p.ID, invalid
	}
	if p.Status == in.Status {
		return p.ID, conflict
	}
	_, err = s.Tx.ExecContext(ctx, "UPDATE products SET status=$1,version=version+1 WHERE id=$2", in.Status, p.ID)
	return p.ID, err
}
func (s Store) AddPrice(ctx context.Context, in PriceInput) (string, error) {
	amount, ok := minor(in.Amount)
	renew, ok2 := minor(in.Renew)
	if !ok || !ok2 || !cycle(in.Cycle) || in.Currency != s.Currency {
		return "", invalid
	}
	p, err := s.lock(ctx, in.ProductID, true)
	if err != nil {
		return "", err
	}
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO product_prices(product_id,cycle,currency,amount_minor,renew_minor,valid_from,revision)
 SELECT $1,$2,$3,$4,$5,coalesce($6::timestamptz,clock_timestamp()),coalesce(max(revision),0)+1
 FROM product_prices WHERE product_id=$1 AND cycle=$2 AND currency=$3`, p.ID, in.Cycle, s.Currency, amount, renew, in.ValidFrom)
	if err == nil && p.CostChanged {
		_, err = s.Tx.ExecContext(ctx, "UPDATE products SET cost_changed=false WHERE id=$1", p.ID)
	}
	return p.ID, err
}
func (s Store) AddMapping(ctx context.Context, in MappingInput) (string, error) {
	if !ValidID(in.AccountID) || !text(in.RemoteSKU, 96) {
		return "", invalid
	}
	var enabled bool
	err := s.Tx.QueryRowContext(ctx, "SELECT status='enabled' FROM upstream_accounts WHERE id=$1 FOR SHARE", in.AccountID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !enabled {
		return "", Unavailable
	}
	if err != nil {
		return "", err
	}
	// Serialize with imports without blocking quotes on other products.
	if _, err = s.Tx.ExecContext(ctx, "SELECT account_id FROM upstream_catalogs WHERE account_id=$1 FOR UPDATE", in.AccountID); err != nil {
		return "", err
	}
	p, err := s.lock(ctx, in.ProductID, true)
	if err != nil {
		return "", err
	}
	if !p.Options.compatible(in.OptionMap) {
		return p.ID, invalid
	}
	raw, err := json.Marshal(in.OptionMap)
	if err != nil {
		return p.ID, err
	}
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO product_mappings(product_id,account_id,remote_sku,option_map,revision)
 SELECT $1,$2,$3,$4,coalesce(max(revision),0)+1 FROM product_mappings WHERE product_id=$1`, p.ID, in.AccountID, in.RemoteSKU, string(raw))
	if err == nil && p.Source != nil {
		_, err = s.Tx.ExecContext(ctx, `UPDATE products SET source_account=NULL,source_sku=NULL,source_data=NULL,sold_out=false,cost_changed=false
 WHERE id=$1 AND (source_account<>$2 OR source_sku<>$3)`, p.ID, in.AccountID, in.RemoteSKU)
	}
	return p.ID, err
}
func (s Store) mapping(ctx context.Context, p Product) (string, int, error) {
	var id string
	var rev int
	var enabled bool
	var raw []byte
	err := s.Tx.QueryRowContext(ctx, `SELECT m.id,m.revision,m.option_map,a.status='enabled' FROM product_mappings m
 JOIN upstream_accounts a ON a.id=m.account_id WHERE m.product_id=$1 ORDER BY m.revision DESC LIMIT 1 FOR SHARE OF a`, p.ID).Scan(&id, &rev, &raw, &enabled)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!enabled || !mappingFits(p.Options, raw)) {
		return "", 0, access.Problem{Status: 409, Code: "mapping_required"}
	}
	return id, rev, err
}
func mappingFits(options Schema, raw []byte) bool {
	var m map[string]string
	return json.Unmarshal(raw, &m) == nil && options.compatible(m)
}
