// Package mofangfinance implements the built-in 魔方财务 (member API) adapter.
//
// The default dialect is the frontend member API (no /v1 prefix): POST
// /zjmf_api_login, header "authorization: JWT <token>", Origin and Referer
// required, JSON bodies. options.api_style=v1 selects the /v1 client API, and
// auto tries the frontend dialect first and falls back to v1 when the route is
// missing.
//
//	POST /zjmf_api_login          username + password(API 密钥)
//	GET  /user_info               credit is the balance, in yuan
//	GET  /cart/all                groups; GET /cart/index?gid= has prices
//	GET  /cart/get_product_config?pid=   config options when the panel returns them
//	POST /cart/add_to_shop        checkout=1, host, configoption
//	POST /cart/settle             checkout=1, pos=[position]
//	POST /apply_credit            invoiceid, use_credit=1, enough=1
//	GET  /host/list               match the new host by invoice_id
//	GET  /host/details?host_id=   host_data.nextduedate (unix seconds), domainstatus, cloud_os
//	POST /host/renew              hostid + billingcycles (plural). billingcycle alone is 400
//	POST /provision/default       id, func, is_api=1. func: on/off/reboot/status/vnc/reinstall/crack_pass
//	GET  /provision/chart/:id     type=cpu|memory|disk|flow, start and end in milliseconds
//
// options.control=dcim sends power, reinstall, rescue and password to /dcim/*.
// Host type dcimcloud (魔方云) stays on POST /provision/default for on, off,
// reboot, hard_off, reinstall, crack_pass, vnc and rescue.
package mofangfinance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/platform"
)

// session is the shared login state of one upstream account. Concurrent
// operations reuse one JWT and one login.
type session struct {
	mu      sync.Mutex
	loginMu sync.Mutex // single-flight: concurrent callers share one login
	jwt     string
	jwtExp  time.Time
	dialect string
}

type Client struct {
	cred    Credentials
	policy  platform.EndpointPolicy
	proxy   *platform.OutboundProxy
	origin  string
	timeout time.Duration
	sess    *session

	funcs  map[string][]modFunc
	warnMu sync.Mutex
	warns  []string
	logger func(context.Context, CallRecord)

	// Checkpoint state of one operation. Every operation gets its own Client,
	// so these fields are never shared between concurrent mutations.
	orderInvoice  string
	orderVerified bool
	saveOrder     func(context.Context, string) error
	clearOrder    func(context.Context) error
	markOrder     func(context.Context) error
	settling      bool
	markSettling  func(context.Context) error
	clearSettling func(context.Context) error
	saveAddon     func(context.Context, string) error
	renewInvoice  string
	saveRenew     func(context.Context, string) error
	usedDCIM      bool

	// Extra durable checkpoints. They are optional: a client without them
	// behaves exactly as before.
	savePositions func(context.Context, []int) error
	markPaying    func(context.Context) error
}

// modFunc is one row of GET /v1/hosts/:id/module.
type modFunc struct {
	Type     string `json:"type"`
	Function string `json:"function"`
	Name     string `json:"name"`
}

// legacy is the no-/v1 frontend API. It is the default. v1 is opt-in.
func (c *Client) legacy() bool {
	c.sess.mu.Lock()
	d := c.sess.dialect
	c.sess.mu.Unlock()
	if d != "" {
		return d != "v1"
	}
	return c.opt("api_style", c.opt("login_mode", "frontend")) != "v1"
}

func (c *Client) SetCallLogger(fn func(context.Context, CallRecord)) { c.logger = fn }

func (c *Client) UseOrderInvoice(id string, verified bool, save func(context.Context, string) error, clear func(context.Context) error, mark func(context.Context) error) {
	c.orderInvoice, c.orderVerified, c.saveOrder, c.clearOrder, c.markOrder = id, verified, save, clear, mark
}

func (c *Client) UseRenewInvoice(id string, save func(context.Context, string) error) {
	c.renewInvoice, c.saveRenew = id, save
}

// UseSettleGuard remembers that a settle call was started but its response was not stored.
func (c *Client) UseSettleGuard(on bool, mark, clear func(context.Context) error) {
	c.settling, c.markSettling, c.clearSettling = on, mark, clear
}

// UseCartPositions stores the cart positions before the settle write, so a
// lost settle answer keeps the evidence of what was ordered.
func (c *Client) UseCartPositions(save func(context.Context, []int) error) { c.savePositions = save }

// UsePaymentGuard commits the payment intent before the payment write, so a
// lost payment answer is never paid a second time.
func (c *Client) UsePaymentGuard(mark func(context.Context) error) { c.markPaying = mark }

func (c *Client) opt(key, def string) string {
	if c.cred.Options == nil {
		return def
	}
	if v := strings.TrimSpace(c.cred.Options[key]); v != "" {
		return v
	}
	return def
}

const (
	pullWorkers         = 8
	upstreamCallTimeout = 20 * time.Second
)

// newClient binds one operation to an authorized endpoint and a shared session.
func newClient(cred Credentials, policy platform.EndpointPolicy, proxy *platform.OutboundProxy, timeout time.Duration, sess *session) *Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	origin := ""
	if base, err := platform.ValidateEndpointPolicy(policy, proxy.Environment); err == nil {
		origin = base.Scheme + "://" + base.Host
	}
	if sess == nil {
		sess = &session{}
	}
	return &Client{cred: cred, policy: policy, proxy: proxy, origin: origin, timeout: timeout, sess: sess}
}

// envelope is the standard member API response: {"status":200,"msg":"...","data":{...}}
// status is a number on most routes and the string "success" on some panels.
type envelope struct {
	Status flexStatus      `json:"status"`
	Msg    string          `json:"msg"`
	Data   json.RawMessage `json:"data"`
	JWT    string          `json:"jwt"`
	body   []byte
}

type flexStatus string

func (s flexStatus) Int64() (int64, error) {
	switch string(s) {
	case "", "null":
		return 0, nil
	case "success":
		return 200, nil
	default:
		return strconv.ParseInt(string(s), 10, 64)
	}
}

func (s *flexStatus) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		*s = ""
		return nil
	}
	if b[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		*s = flexStatus(str)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*s = flexStatus(n.String())
	return nil
}

type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return fmt.Sprintf("上游返回错误(%d): %s", e.Status, e.Msg) }

func (c *Client) validJWT() (string, bool) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()
	if c.sess.jwt != "" && time.Now().Before(c.sess.jwtExp) {
		return c.sess.jwt, true
	}
	return "", false
}

func (c *Client) storeJWT(tok, dialect string) {
	c.sess.mu.Lock()
	c.sess.jwt = tok
	c.sess.jwtExp = time.Now().Add(100 * time.Minute)
	if dialect != "" {
		c.sess.dialect = dialect
	}
	c.sess.mu.Unlock()
}

func (c *Client) invalidateJWT(tok string) {
	c.sess.mu.Lock()
	if c.sess.jwt == tok {
		c.sess.jwt = ""
	}
	c.sess.mu.Unlock()
}

func (c *Client) login(ctx context.Context) (string, error) {
	if tok, ok := c.validJWT(); ok {
		return tok, nil
	}
	c.sess.loginMu.Lock()
	defer c.sess.loginMu.Unlock()
	if tok, ok := c.validJWT(); ok {
		return tok, nil
	}
	mode := c.opt("api_style", c.opt("login_mode", "frontend")) // frontend | v1 | auto
	var errs []string
	try := func(path, dialect string, body any) (string, bool, bool) {
		env, err := c.raw(ctx, http.MethodPost, path, body, "")
		if err != nil {
			if errors.Is(err, ErrRouteMissing) {
				errs = append(errs, err.Error())
				return "", false, true
			}
			errs = append(errs, err.Error())
			return "", false, false
		}
		tok := env.JWT
		if tok == "" && len(env.Data) > 0 {
			var d struct {
				JWT string `json:"jwt"`
			}
			json.Unmarshal(env.Data, &d)
			tok = d.JWT
		}
		if tok == "" || len(tok) > 16384 || strings.ContainsAny(tok, "\r\n\x00") {
			errs = append(errs, firstNonEmpty(env.Msg, "登录失败"))
			return "", false, false
		}
		c.storeJWT(tok, dialect)
		return tok, true, false
	}
	var tok string
	var ok bool
	if mode == "v1" {
		tok, ok, _ = try("/v1/login_api", "v1", url.Values{"account": {c.cred.Username}, "password": {c.cred.Secret}})
	} else {
		var missing bool
		tok, ok, missing = try("/zjmf_api_login", "frontend", map[string]any{"username": c.cred.Username, "password": c.cred.Secret})
		// auto keeps the frontend dialect and only falls back when the route is absent.
		if !ok && mode == "auto" && missing {
			tok, ok, _ = try("/v1/login_api", "v1", url.Values{"account": {c.cred.Username}, "password": {c.cred.Secret}})
		}
	}
	if !ok {
		return "", fmt.Errorf("上游鉴权失败: %s", strings.Join(errs, "; "))
	}
	return tok, nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// send performs one request through the SSRF-hardened outbound proxy. body is
// url.Values (form for POST, query for GET), any JSON value, or nil.
func (c *Client) send(ctx context.Context, method, path string, body any, jwt, accept string) (int, []byte, error) {
	// Some routes still carry their query string in the path; the outbound
	// proxy only accepts a bare relative path plus a separate query.
	query := url.Values{}
	if i := strings.Index(path, "?"); i >= 0 {
		if q, err := url.ParseQuery(path[i+1:]); err == nil {
			for k, vs := range q {
				query[k] = append(query[k], vs...)
			}
		}
		path = path[:i]
	}
	req := platform.OutboundRequest{Endpoint: c.policy, Method: method, Path: path, Headers: map[string]string{"Accept": accept}, Timeout: c.timeout}
	if c.origin != "" {
		req.Headers["Origin"] = c.origin
		req.Headers["Referer"] = c.origin + "/"
	}
	if jwt != "" {
		req.AuthHeaderName, req.AuthHeaderValue = "Authorization", "JWT "+jwt
	}
	switch b := body.(type) {
	case nil:
	case url.Values:
		if method == http.MethodGet {
			for k, vs := range b {
				query[k] = append(query[k], vs...)
			}
		} else {
			req.Body = []byte(b.Encode())
			req.Headers["Content-Type"] = "application/x-www-form-urlencoded"
		}
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			return 0, nil, err
		}
		req.Body = buf
		req.Headers["Content-Type"] = "application/json"
	}
	if len(query) > 0 {
		req.Query = query
	}
	defer clear(req.Body)
	resp, err := c.proxy.Do(ctx, req)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, resp.Body, nil
}

// raw performs a request and decodes the member API envelope.
func (c *Client) raw(ctx context.Context, method, path string, body any, jwt string) (*envelope, error) {
	status, data, err := c.send(ctx, method, path, body, jwt, "application/json, text/plain, */*")
	if err != nil {
		return nil, fmt.Errorf("连接上游失败: %w", err)
	}
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "<") {
		return nil, &APIError{Status: status, Msg: "上游返回了网页而非 JSON: " + truncate(trimmed, 150)}
	}
	env := &envelope{body: data}
	if err := json.Unmarshal(data, env); err != nil {
		return nil, &APIError{Status: status, Msg: "无效的响应: " + truncate(string(data), 200)}
	}
	// A server failure is not a business rejection.
	if status >= 500 {
		return env, &APIError{Status: status, Msg: http.StatusText(status)}
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return env, fmt.Errorf("%w: %d %s", ErrRouteMissing, status, path)
	}
	st, _ := env.Status.Int64()
	if status == 401 || st == 401 || st == 405 {
		return env, &APIError{Status: 401, Msg: firstNonEmpty(env.Msg, "未授权")}
	}
	// 200 ok; 201 is also used as success in the official samples; 1001 = balance paid the invoice.
	// 406 is not proof the host was deleted. Callers check /host/details or the host list before treating it as gone.
	if st == 406 || status == 406 {
		return env, &APIError{Status: 406, Msg: firstNonEmpty(env.Msg, "不能执行该操作")}
	}
	if st != 0 && st != 200 && st != 201 && st != 1001 {
		return env, &APIError{Status: int(st), Msg: firstNonEmpty(env.Msg, "请求失败")}
	}
	if status >= 400 {
		return env, &APIError{Status: status, Msg: firstNonEmpty(env.Msg, http.StatusText(status))}
	}
	return env, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// call is an authenticated request that re-logins once on 401.
func (c *Client) call(ctx context.Context, method, path string, body any, out any) (*envelope, error) {
	start := time.Now()
	env, err := c.callOnce(ctx, method, path, body, out)
	c.emitLog(ctx, method, path, body, env, err, time.Since(start))
	return env, err
}

func (c *Client) callOnce(ctx context.Context, method, path string, body any, out any) (*envelope, error) {
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := c.login(ctx)
		if err != nil {
			return nil, err
		}
		env, err := c.raw(ctx, method, path, body, tok)
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == 401 && attempt == 0 {
			c.invalidateJWT(tok)
			continue
		}
		if err != nil {
			return env, err
		}
		if secondVerify(env.Data) {
			return env, &APIError{Status: 400, Msg: "上游要求二次验证，API 无法完成该操作"}
		}
		if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
			if err := json.Unmarshal(env.Data, out); err != nil {
				return env, fmt.Errorf("解析上游数据失败: %w", err)
			}
		}
		return env, nil
	}
	return nil, errors.New("上游鉴权失败")
}

func (c *Client) emitLog(ctx context.Context, method, path string, body any, env *envelope, err error, d time.Duration) {
	if c.logger == nil || strings.Contains(path, "login") {
		return
	}
	rec := CallRecord{Method: method, Path: path, Request: redact(body), DurationMS: int(d.Milliseconds()), Result: "success"}
	if err != nil {
		rec.Result, rec.Message = "error", err.Error()
	} else if env != nil {
		st, _ := env.Status.Int64()
		rec.Message = fmt.Sprintf("status=%d", st)
		if env.Msg != "" {
			rec.Message += " msg=" + env.Msg
		}
		if len(rec.Message) > 500 {
			rec.Message = rec.Message[:500]
		}
	}
	c.logger(ctx, rec)
}

func redact(v any) any {
	switch x := v.(type) {
	case url.Values:
		m := map[string]any{}
		for k, vs := range x {
			if sensitiveKey(k) {
				m[k] = "***"
				continue
			}
			if len(vs) == 1 {
				m[k] = vs[0]
			} else {
				m[k] = vs
			}
		}
		return m
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if sensitiveKey(k) {
				out[k] = "***"
				continue
			}
			out[k] = redact(val)
		}
		return out
	default:
		return v
	}
}

func sensitiveKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range []string{"password", "passwd", "secret", "token", "apikey", "api_key", "jwt"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return k == "pass" || k == "pwd" || strings.HasSuffix(k, "_pass")
}

// money parses ZJMF price strings ("12.30", 12.3, "") into cents.
type money int64

func (m *money) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*m = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*m = 0
		return nil
	}
	*m = money(int64(f*100 + 0.5))
	return nil
}

// flexStr accepts JSON strings or numbers.
type flexStr string

func (f *flexStr) UnmarshalJSON(b []byte) error {
	*f = flexStr(strings.Trim(string(b), `"`))
	if *f == "null" {
		*f = ""
	}
	return nil
}

func secondVerify(raw json.RawMessage) bool {
	if len(raw) == 0 || raw[0] != '{' {
		return false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	v := m["second_verify"]
	s := strings.TrimSpace(string(v))
	return s != "" && s != "null" && s != "[]" && s != "{}"
}

func (c *Client) Account(ctx context.Context) (*Account, error) {
	if c.legacy() {
		return c.legacyAccount(ctx)
	}
	var d struct {
		Client struct {
			Email    string `json:"email"`
			Phone    string `json:"phone"`
			Username string `json:"username"`
			Credit   money  `json:"credit"`
		} `json:"client"`
	}
	if _, err := c.call(ctx, http.MethodGet, "/v1/user", nil, &d); err != nil {
		return nil, err
	}
	name := firstNonEmpty(d.Client.Email, d.Client.Phone, d.Client.Username, c.cred.Username)
	return &Account{Username: name, Balance: int64(d.Client.Credit), Currency: "CNY"}, nil
}

type zProduct struct {
	ID           flexStr `json:"id"`
	Type         string  `json:"type"`
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	Billingcycle string  `json:"billingcycle"`
	ProductPrice money   `json:"product_price"`
	StockControl int     `json:"stock_control"`
	Qty          int     `json:"qty"`
}

type zCatalog struct {
	FirstGroup []struct {
		ID    flexStr `json:"id"`
		Name  string  `json:"name"`
		Group []struct {
			ID      flexStr    `json:"id"`
			Name    string     `json:"name"`
			Product []zProduct `json:"product"`
		} `json:"group"`
	} `json:"first_group"`
}

func (c *Client) catalog(ctx context.Context) (*zCatalog, error) {
	var d zCatalog
	if _, err := c.call(ctx, http.MethodGet, "/v1/products", nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (c *Client) Groups(ctx context.Context) ([]Group, error) {
	if c.legacy() {
		return c.legacyGroups(ctx)
	}
	cat, err := c.catalog(ctx)
	if err != nil {
		return nil, err
	}
	out := []Group{}
	for _, fg := range cat.FirstGroup {
		for _, g := range fg.Group {
			name := g.Name
			if fg.Name != "" {
				name = fg.Name + " / " + g.Name
			}
			out = append(out, Group{ID: string(g.ID), Name: name})
		}
	}
	return out, nil
}

type zConfig struct {
	Products struct {
		ID          flexStr `json:"id"`
		Name        string  `json:"name"`
		Description string  `json:"description"`
		Cycle       []struct {
			Billingcycle string `json:"billingcycle"`
			ProductPrice money  `json:"product_price"`
			SetupFee     money  `json:"setup_fee"`
		} `json:"cycle"`
		Configoptions []zOption `json:"configoptions"`
		StockControl  int       `json:"stock_control"`
		Qty           int       `json:"qty"`
		Hidden        int       `json:"hidden"`
		Retired       int       `json:"retired"`
		Status        string    `json:"status"`
	}
}

type zOption struct {
	ID         flexStr         `json:"id"`
	Name       string          `json:"name"`
	Type       int             `json:"type"`
	QtyMinimum int             `json:"qty_minimum"`
	QtyMaximum int             `json:"qty_maximum"`
	Unit       string          `json:"unit"`
	Sub        json.RawMessage `json:"sub"`
}

type zSub struct {
	ID              flexStr
	OptionName      string
	OptionNameFirst string
	Pricing         money
	Default         bool
}

func (c *Client) productConfig(ctx context.Context, id string) (*zConfig, error) {
	if c.legacy() {
		cfg, _, err := c.legacyProductConfig(ctx, id)
		return cfg, err
	}
	ctx, cancel := context.WithTimeout(ctx, upstreamCallTimeout)
	defer cancel()
	var wrap struct {
		Products json.RawMessage `json:"products"`
	}
	if _, err := c.call(ctx, http.MethodGet, "/v1/productsconfig", url.Values{"product_id": {id}}, &wrap); err != nil {
		return nil, err
	}
	cfg := &zConfig{}
	raw := bytes.TrimSpace(wrap.Products)
	if len(raw) > 0 && raw[0] == '[' {
		var arr []struct {
			ID          flexStr `json:"id"`
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Cycle       []struct {
				Billingcycle string `json:"billingcycle"`
				ProductPrice money  `json:"product_price"`
				SetupFee     money  `json:"setup_fee"`
			} `json:"cycle"`
			Configoptions []zOption `json:"configoptions"`
			StockControl  int       `json:"stock_control"`
			Qty           int       `json:"qty"`
			Hidden        int       `json:"hidden"`
			Retired       int       `json:"retired"`
			Status        string    `json:"status"`
		}
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, err
		}
		if len(arr) > 0 {
			cfg.Products.ID = arr[0].ID
			cfg.Products.Name = arr[0].Name
			cfg.Products.Description = arr[0].Description
			cfg.Products.Cycle = arr[0].Cycle
			cfg.Products.Configoptions = arr[0].Configoptions
			cfg.Products.StockControl = arr[0].StockControl
			cfg.Products.Qty = arr[0].Qty
			cfg.Products.Hidden = arr[0].Hidden
			cfg.Products.Retired = arr[0].Retired
			cfg.Products.Status = arr[0].Status
		}
	} else if len(raw) > 0 {
		var prod map[string]any
		if err := json.Unmarshal(raw, &prod); err != nil {
			return nil, err
		}
		parsed, err := configFromProduct(prod)
		if err != nil {
			return nil, err
		}
		return parsed, nil
	}
	return cfg, nil
}

// parseSubs accepts the flat sub array and the OS-family object
// ({"CentOS":{"child":[{"id","version","pricing"}]}}) from the productsconfig document.
func parseSubs(raw json.RawMessage) []zSub {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var arr []struct {
		ID              flexStr `json:"id"`
		OptionName      string  `json:"option_name"`
		OptionNameFirst string  `json:"option_name_first"`
		Pricing         money   `json:"pricing"`
		Version         string  `json:"version"`
		IsDefault       int     `json:"is_default"`
		Default         int     `json:"default"`
		Selected        int     `json:"selected"`
	}
	if json.Unmarshal(raw, &arr) == nil && (len(arr) > 0 || (len(raw) > 0 && raw[0] == '[')) {
		out := make([]zSub, 0, len(arr))
		for _, s := range arr {
			name := s.OptionName
			if name == "" {
				name = s.Version
			}
			display, fam := splitChoiceName(name)
			first := cleanChoiceHint(s.OptionNameFirst, fam)
			out = append(out, zSub{ID: s.ID, OptionName: display, OptionNameFirst: first, Pricing: s.Pricing, Default: s.IsDefault == 1 || s.Default == 1 || s.Selected == 1})
		}
		return out
	}
	var obj map[string]struct {
		Child []struct {
			ID      flexStr `json:"id"`
			Version string  `json:"version"`
			Pricing money   `json:"pricing"`
		} `json:"child"`
		Area []struct {
			ID      flexStr `json:"id"`
			Area    string  `json:"area"`
			AreaZh  string  `json:"area_zh"`
			Pricing money   `json:"pricing"`
		} `json:"area"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	out := []zSub{}
	for fam, g := range obj {
		for _, ch := range g.Child {
			name := ch.Version
			if name == "" {
				name = fam
			}
			display, hinted := splitChoiceName(name)
			out = append(out, zSub{ID: ch.ID, OptionName: display, OptionNameFirst: cleanChoiceHint(fam, hinted), Pricing: ch.Pricing})
		}
		for _, a := range g.Area {
			name := firstNonEmpty(a.AreaZh, a.Area, fam)
			display, hinted := splitChoiceName(name)
			out = append(out, zSub{ID: a.ID, OptionName: display, OptionNameFirst: cleanChoiceHint(display, hinted), Pricing: a.Pricing})
		}
	}
	return out
}

// optionKind maps ZJMF configoption type codes and `key|label` names to a normalized kind.
// Type codes come from the 魔方财务 productsconfig docs. Some panels name the key before the pipe.
func optionKind(typ int, name string) string {
	key := name
	if i := strings.Index(name, "|"); i >= 0 {
		key = name[:i]
	}
	if k := kindFromKey(key); k != "" {
		return k
	}
	switch typ {
	case 5:
		return "os"
	case 12:
		return "location"
	case 10, 11, 18:
		return "bandwidth"
	case 6, 7, 16:
		return "cpu"
	case 8, 9, 17:
		return "memory"
	case 13, 14, 19:
		return "sysdisk"
	}
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "数据盘"):
		return "disk"
	case strings.Contains(n, "系统盘"):
		return "sysdisk"
	case strings.Contains(n, "操作系统") || strings.Contains(n, "os"):
		return "os"
	case strings.Contains(n, "区域") || strings.Contains(n, "机房"):
		return "location"
	case strings.Contains(n, "带宽"):
		return "bandwidth"
	case strings.Contains(n, "cpu") || strings.Contains(n, "核心"):
		return "cpu"
	case strings.Contains(n, "内存"):
		return "memory"
	case strings.Contains(n, "ip"):
		return "ip"
	}
	return "other"
}

func kindFromKey(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "os", "system", "image":
		return "os"
	case "area", "region", "location", "zone":
		return "location"
	case "cpu":
		return "cpu"
	case "memory", "mem", "ram":
		return "memory"
	case "bandwidth", "bw", "net":
		return "bandwidth"
	case "ip", "ip_num", "ipnum", "ip_count", "ipcount":
		return "ip"
	case "data_disk", "datadisk", "data", "disk":
		return "disk"
	case "system_disk", "sys_disk", "sysdisk":
		return "sysdisk"
	}
	return ""
}

// splitChoiceName strips the config_groups choice encoding.
// "12|CentOS^CentOS-7.6.1810-x64" becomes display "CentOS-7.6.1810-x64" and family "CentOS".
// "5|香港" becomes "香港" with an empty family. The sub id stays on the choice, not in the name.
func splitChoiceName(raw string) (display, family string) {
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, "|"); i >= 0 {
		left := strings.TrimSpace(raw[:i])
		right := strings.TrimSpace(raw[i+1:])
		if left != "" && right != "" {
			raw = right
		}
	}
	if i := strings.Index(raw, "^"); i >= 0 {
		family = strings.TrimSpace(raw[:i])
		display = strings.TrimSpace(raw[i+1:])
		if display == "" {
			display = family
		}
		return display, family
	}
	return raw, ""
}

func cleanChoiceHint(existing, family string) string {
	existing = strings.TrimSpace(existing)
	if existing == "" {
		return family
	}
	display, fam := splitChoiceName(existing)
	if fam != "" {
		return fam
	}
	if family != "" && display == existing {
		return family
	}
	return display
}

func optionLabel(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.Index(name, "|"); i >= 0 {
		if label := strings.TrimSpace(name[i+1:]); label != "" {
			return label
		}
		return strings.TrimSpace(name[:i])
	}
	return name
}

func isQuantityType(typ int) bool {
	switch typ {
	case 4, 7, 9, 11, 14, 15, 16, 17, 18, 19:
		return true
	}
	return false
}

var numRe = regexp.MustCompile(`\d+`)

func firstInt(s string) int {
	m := numRe.FindString(s)
	v, _ := strconv.Atoi(m)
	return v
}

// osFamily guesses the distro family from names like "CentOS-7.6-x64" / "Windows Server 2019".
func osFamily(name string) (string, string) {
	l := strings.ToLower(name)
	for _, f := range []string{"centos", "debian", "ubuntu", "windows", "rocky", "almalinux", "alma", "fedora", "opensuse"} {
		if strings.Contains(l, f) {
			fam := map[string]string{"centos": "CentOS", "debian": "Debian", "ubuntu": "Ubuntu", "windows": "Windows",
				"rocky": "Rocky", "almalinux": "AlmaLinux", "alma": "AlmaLinux", "fedora": "Fedora", "opensuse": "openSUSE"}[f]
			ver := strings.TrimSpace(numVer.FindString(name))
			return fam, ver
		}
	}
	return "Other", ""
}

var numVer = regexp.MustCompile(`\d+(\.\d+)*`)

// PullProduct reads one product's config, including config_groups, without a full catalog pull.
func (c *Client) PullProduct(ctx context.Context, id string) (Product, error) {
	p := Product{ID: id, Prices: map[string]int64{}, Stock: -1, IPCount: 1}
	if c.legacy() {
		cfg, raw, err := c.legacyProductConfig(ctx, id)
		if err != nil {
			return p, err
		}
		if cfg != nil {
			if cfg.Products.Name != "" {
				p.Name = cfg.Products.Name
			}
			if cfg.Products.Description != "" {
				p.Description = stripTags(cfg.Products.Description)
			}
			applyConfig(&p, cfg)
			applyLooseResources(&p, raw)
		}
	} else {
		cfg, err := c.productConfig(ctx, id)
		if err != nil {
			return p, err
		}
		if cfg != nil {
			if cfg.Products.Name != "" {
				p.Name = cfg.Products.Name
			}
			applyConfig(&p, cfg)
		}
	}
	fillSpecs(&p)
	p.Prices = normalizePriceMap(p.Prices)
	return p, nil
}

func (c *Client) Products(ctx context.Context) ([]Product, error) {
	c.resetWarnings()
	if c.legacy() {
		return c.legacyProducts(ctx)
	}
	cat, err := c.catalog(ctx)
	if err != nil {
		return nil, err
	}
	out := []Product{}
	for _, fg := range cat.FirstGroup {
		for _, g := range fg.Group {
			gname := g.Name
			if fg.Name != "" {
				gname = fg.Name + " / " + g.Name
			}
			for _, zp := range g.Product {
				p := Product{ID: string(zp.ID), GroupID: string(g.ID), GroupName: gname, Name: zp.Name,
					Description: stripTags(zp.Description), Type: zp.Type, Prices: map[string]int64{}, Stock: -1, IPCount: 1}
				if zp.StockControl == 1 {
					p.Stock = zp.Qty
				}
				if zp.Billingcycle != "" {
					p.Prices[canonCycle(zp.Billingcycle)] = int64(zp.ProductPrice)
				}
				out = append(out, p)
			}
		}
	}
	runPool(len(out), pullWorkers, func(i int) {
		cfg, err := c.productConfig(ctx, out[i].ID)
		if err != nil {
			c.noteWarn(fmt.Sprintf("商品 %s %s: %s", out[i].ID, out[i].Name, err.Error()))
		} else if cfg != nil {
			applyConfig(&out[i], cfg)
		}
		fillSpecs(&out[i])
		out[i].Prices = normalizePriceMap(out[i].Prices)
	})
	return out, nil
}

func applyConfig(p *Product, cfg *zConfig) {
	if p.Prices == nil {
		p.Prices = map[string]int64{}
	}
	for _, cy := range cfg.Products.Cycle {
		if cy.ProductPrice > 0 || cy.SetupFee > 0 {
			key := canonCycle(cy.Billingcycle)
			p.Prices[key] = int64(cy.ProductPrice + cy.SetupFee)
		}
	}
	if cfg.Products.StockControl == 1 {
		p.Stock = cfg.Products.Qty
	}
	cycles := []string{}
	for _, cy := range cfg.Products.Cycle {
		if key := canonCycle(cy.Billingcycle); key != "" {
			cycles = append(cycles, key)
		}
	}
	if len(cycles) == 0 {
		cycles = []string{"monthly"}
	}
	if p.Fixed == nil {
		p.Fixed = map[string]string{}
	}
	for _, o := range cfg.Products.Configoptions {
		kind := optionKind(o.Type, o.Name)
		opt := ConfigOption{ID: string(o.ID), Name: optionLabel(o.Name), Kind: kind, Type: o.Type, Min: o.QtyMinimum, Max: o.QtyMaximum, Unit: o.Unit}
		subs := parseSubs(o.Sub)
		for _, s := range subs {
			// productsconfig returns one sub.pricing, not a price per cycle. Copy it onto every cycle the product lists.
			price := map[string]int64{}
			for _, cy := range cycles {
				price[canonCycle(cy)] = int64(s.Pricing)
			}
			opt.Choices = append(opt.Choices, ConfigChoice{ID: string(s.ID), Name: s.OptionName, Price: price})
			if kind == "os" && s.ID != "" {
				fam, ver := osFamily(s.OptionName)
				if hint := strings.TrimSpace(s.OptionNameFirst); hint != "" {
					if f, _ := osFamily(hint); f != "Other" {
						fam = f
					} else if fam == "Other" {
						fam = hint
					}
				}
				p.OSList = append(p.OSList, OS{ID: string(s.ID), Family: fam, Version: ver, Name: s.OptionName})
			}
		}
		chosen, ok := lowestSub(subs)
		// OS is always chosen at checkout. A region is fixed only when there is a single choice.
		userPicks := kind == "os" || (kind == "location" && len(subs) > 1)
		if ok && !userPicks && !isQuantityType(o.Type) && o.ID != "" && chosen.ID != "" {
			p.Fixed[string(o.ID)] = string(chosen.ID)
		}
		if ok {
			n := firstInt(firstNonEmpty(chosen.OptionNameFirst, chosen.OptionName))
			applyResource(p, kind, n, chosen.OptionName)
		}
		if isQuantityType(o.Type) && o.QtyMinimum > 0 {
			applyResource(p, kind, o.QtyMinimum, o.Unit)
			if o.ID != "" {
				p.Fixed[string(o.ID)] = strconv.Itoa(o.QtyMinimum)
			}
		}
		p.Options = append(p.Options, opt)
	}
}

func applyResource(p *Product, kind string, n int, name string) {
	if n <= 0 {
		return
	}
	switch kind {
	case "cpu":
		p.CPU = n
	case "memory":
		if strings.Contains(strings.ToUpper(name), "G") && n < 128 {
			p.MemoryMB = n * 1024
		} else {
			p.MemoryMB = n
		}
	case "sysdisk":
		p.DiskGB = n
	case "bandwidth":
		p.BandwidthMbps = n
	case "ip":
		p.IPCount = n
	}
}

func lowestSub(subs []zSub) (zSub, bool) {
	if len(subs) == 0 {
		return zSub{}, false
	}
	best := -1
	bestN, bestID := 0, 0
	for i, s := range subs {
		if s.Default {
			return s, true
		}
		n := firstInt(firstNonEmpty(s.OptionNameFirst, s.OptionName))
		id, _ := strconv.Atoi(string(s.ID))
		if best < 0 || n < bestN || (n == bestN && (bestID == 0 || id < bestID)) {
			best, bestN, bestID = i, n, id
		}
	}
	return subs[best], true
}

func subByID(subs []zSub, id string) bool {
	for _, s := range subs {
		if string(s.ID) == id {
			return true
		}
	}
	return false
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

func stripTags(s string) string { return strings.TrimSpace(tagRe.ReplaceAllString(s, " ")) }

// buildConfigOption maps our order request onto the upstream product's config options.
// Every non-optional option is sent as configoption[id]=subid. OS and a multi-choice area use the buyer's ids.
func buildConfigOption(cfg *zConfig, req OrderRequest) map[string]any {
	out := map[string]any{}
	for k, v := range req.RawConfig {
		if v == nil || v == "" {
			continue
		}
		out[k] = v
	}
	if cfg == nil {
		return out
	}
	for _, o := range cfg.Products.Configoptions {
		id := string(o.ID)
		if id == "" {
			continue
		}
		kind := optionKind(o.Type, o.Name)
		subs := parseSubs(o.Sub)
		if isQuantityType(o.Type) {
			target := o.QtyMinimum
			switch kind {
			case "bandwidth":
				target += req.ExtraBandwidth
			case "ip":
				target += req.ExtraIPs
			case "disk":
				if req.DataDiskGB > 0 {
					target = req.DataDiskGB
				}
			}
			if target < o.QtyMinimum {
				target = o.QtyMinimum
			}
			out[id] = target
			continue
		}
		chosen, ok := lowestSub(subs)
		switch kind {
		case "os":
			if req.OSID != "" && subByID(subs, req.OSID) {
				out[id] = req.OSID
			} else if ok {
				out[id] = string(chosen.ID)
			}
		case "location":
			if req.AreaID != "" && subByID(subs, req.AreaID) {
				out[id] = req.AreaID
			} else if len(subs) == 1 && subs[0].ID != "" {
				out[id] = string(subs[0].ID)
			}
		case "bandwidth":
			if req.ExtraBandwidth > 0 {
				if pick := pickChoice(subs, firstInt(chosen.OptionName)+req.ExtraBandwidth); pick != "" {
					out[id] = pick
					continue
				}
			}
			if ok {
				out[id] = string(chosen.ID)
			}
		case "ip":
			base := 0
			if ok {
				base = firstInt(firstNonEmpty(chosen.OptionNameFirst, chosen.OptionName))
			}
			if req.ExtraIPs > 0 {
				if pick := pickChoice(subs, base+req.ExtraIPs); pick != "" {
					out[id] = pick
					continue
				}
			}
			if ok {
				out[id] = string(chosen.ID)
			}
		case "disk":
			if req.DataDiskGB > 0 {
				if pick := pickChoice(subs, req.DataDiskGB); pick != "" {
					out[id] = pick
					continue
				}
			}
			if ok {
				out[id] = string(chosen.ID)
			}
		default:
			if ok {
				out[id] = string(chosen.ID)
			}
		}
	}
	return out
}

func pickChoice(subs []zSub, target int) string {
	best, bestVal := "", -1
	largest, largestVal := "", -1
	for _, s := range subs {
		v := firstInt(firstNonEmpty(s.OptionNameFirst, s.OptionName))
		if v >= target && (bestVal == -1 || v < bestVal) {
			best, bestVal = string(s.ID), v
		}
		if v > largestVal {
			largest, largestVal = string(s.ID), v
		}
	}
	if best == "" {
		return largest
	}
	return best
}

// pay settles an upstream invoice from the upstream account balance.
func (c *Client) pay(ctx context.Context, invoiceID string) ([]string, error) {
	if c.legacy() {
		return c.legacyPay(ctx, invoiceID)
	}
	var d struct {
		HostID []flexStr `json:"hostid"`
	}
	env, err := c.call(ctx, http.MethodPost, "/v1/invoices/"+invoiceID+"/fund", url.Values{"id": {invoiceID}}, &d)
	if err != nil {
		return nil, err
	}
	if st, _ := env.Status.Int64(); st != 1001 {
		return nil, &APIError{Status: int(st), Msg: "上游余额不足，账单未完成支付 (invoice " + invoiceID + ")"}
	}
	return flexIDs(d.HostID), nil
}

func flexIDs(in []flexStr) []string {
	out := []string{}
	for _, h := range in {
		if h != "" {
			out = append(out, string(h))
		}
	}
	return out
}

// checkPassword rejects passwords the member API would refuse (8–20 chars,
// upper+lower+digit, no symbols) before anything is sent upstream, so the order
// fails with a clear message instead of being left pending. An empty password
// is left to upstream.
func checkPassword(password string) error {
	if password == "" {
		return nil
	}
	if err := validateAlnumPassword(password); err != nil {
		return fmt.Errorf("%w: %s", ErrOrderRejected, alnumPasswordError)
	}
	return nil
}

func checkHostPassword(password string) error {
	if password == "" {
		return nil
	}
	return validateAlnumPassword(password)
}

func (c *Client) CreateOrder(ctx context.Context, req OrderRequest) (*OrderResult, error) {
	if err := checkPassword(req.Password); err != nil {
		return nil, err
	}
	if c.legacy() {
		return c.legacyCreateOrder(ctx, req)
	}
	if c.settling || c.orderInvoice != "" {
		return nil, errors.New("已有上游结算记录，请人工核对")
	}
	cfg, err := c.productConfig(ctx, req.ProductID)
	if err != nil {
		return nil, err
	}
	co := buildConfigOption(cfg, req)
	coJSON, _ := json.Marshal(co)
	form := url.Values{
		"product_id":   {req.ProductID},
		"billingcycle": {req.Cycle},
		"qty":          {"1"},
		"host":         {req.Hostname},
		"password":     {req.Password},
		"configoption": {string(coJSON)},
	}
	c.call(ctx, http.MethodDelete, "/v1/cart/clear", nil, nil)
	if _, err := c.call(ctx, http.MethodPost, "/v1/cart/products", form, nil); err != nil {
		return nil, fmt.Errorf("加入上游购物车失败: %w", err)
	}
	var settle struct {
		InvoiceID flexStr   `json:"invoiceid"`
		OrderID   flexStr   `json:"orderid"`
		HostID    []flexStr `json:"hostid"`
	}
	if c.savePositions != nil {
		if err := c.savePositions(ctx, []int{0}); err != nil {
			return nil, err
		}
	}
	if c.markSettling != nil {
		if err := c.markSettling(ctx); err != nil {
			return nil, err
		}
	}
	env, err := c.call(ctx, http.MethodPost, "/v1/cart/checkout", url.Values{
		"payment":     {c.opt("payment", "credit")},
		"position[0]": {"0"},
	}, &settle)
	if err != nil {
		return nil, fmt.Errorf("上游结算失败: %w", err)
	}
	res := &OrderResult{InvoiceID: string(settle.InvoiceID), OrderID: string(settle.OrderID)}
	if st, _ := env.Status.Int64(); st == 1001 {
		if ids := flexIDs(settle.HostID); len(ids) > 0 {
			res.HostID = ids[0]
			return res, nil
		}
		res.HostID, _ = c.findHost(ctx, req.Hostname)
		return res, nil
	}
	if settle.InvoiceID == "" {
		return res, errors.New("上游未返回账单号")
	}
	if c.saveOrder != nil {
		if err := c.saveOrder(ctx, res.InvoiceID); err != nil {
			return res, fmt.Errorf("保存上游账单失败，停止付款: %w", err)
		}
	}
	if c.markPaying != nil {
		if err := c.markPaying(ctx); err != nil {
			return res, err
		}
	}
	hosts, err := c.pay(ctx, string(settle.InvoiceID))
	if err != nil {
		return res, err
	}
	if len(hosts) > 0 {
		res.HostID = hosts[0]
	} else {
		res.HostID, _ = c.findHost(ctx, req.Hostname)
	}
	return res, nil
}

func (c *Client) findHost(ctx context.Context, hostname string) (string, error) {
	if hostname == "" {
		return "", nil
	}
	var raw json.RawMessage
	path := "/v1/hosts"
	q := url.Values{"page": {"1"}, "limit": {"50"}, "keywords": {hostname}}
	if c.legacy() {
		path = "/host/list"
	}
	if _, err := c.call(ctx, http.MethodGet, path, q, &raw); err != nil {
		return "", err
	}
	for _, h := range parseHostList(raw) {
		if h.Domain == hostname || h.Hostname == hostname {
			return string(h.ID), nil
		}
	}
	return "", nil
}

type zHost struct {
	HostType         string   `json:"type"`
	ID               flexStr  `json:"id"`
	Domain           string   `json:"domain"`
	ProductID        flexStr  `json:"product_id"`
	ProductName      string   `json:"product_name"`
	Billingcycle     string   `json:"billingcycle"`
	Amount           money    `json:"amount"`
	Nextduedate      flexInt  `json:"nextduedate"`
	Dedicatedip      string   `json:"dedicatedip"`
	Assignedips      []string `json:"assignedips"`
	Domainstatus     string   `json:"domainstatus"`
	DomainstatusDesc string   `json:"domainstatus_desc"`
	SuspendReason    string   `json:"suspendreason"`
	Username         string   `json:"username"`
	Password         string   `json:"password"`
	OS               string   `json:"os"`
	Port             int      `json:"port"`
	IPNum            int      `json:"ip_num"`
	PowerStatus      string   `json:"power_status"`
	ConfigOption     []struct {
		Name  string  `json:"name"`
		Value flexStr `json:"value"`
	} `json:"config_option"`
}

// NormalizeStatus maps ZJMF domainstatus onto the local service status.
// Power state is not part of this mapping.
func NormalizeStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active":
		return "active"
	case "suspended":
		return "suspended"
	case "deleted", "terminated":
		return "deleted"
	case "cancelled", "fraud":
		return "cancelled"
	case "pending":
		return "pending"
	default:
		return "unknown"
	}
}

func (c *Client) Host(ctx context.Context, hostID string) (*Host, error) {
	if c.legacy() {
		return c.legacyHost(ctx, hostID)
	}
	var d struct {
		Host zHost `json:"host"`
	}
	if _, err := c.call(ctx, http.MethodGet, "/v1/hosts/"+hostID, nil, &d); err != nil {
		if is406(err) {
			return nil, fmt.Errorf("%w: %s", ErrHostGone, err.Error())
		}
		return nil, err
	}
	z := d.Host
	h := &Host{HostType: z.HostType, ID: string(z.ID), ProductID: string(z.ProductID), Name: z.ProductName, Hostname: z.Domain,
		Status: NormalizeStatus(z.Domainstatus), DomainStatus: z.Domainstatus, StatusDesc: z.DomainstatusDesc,
		SuspendReason: z.SuspendReason, PowerStatus: z.PowerStatus, IP: z.Dedicatedip, IPs: z.Assignedips,
		Username: z.Username, Password: z.Password, Port: z.Port, OS: z.OS, Cycle: z.Billingcycle,
		Amount: int64(z.Amount), IPCount: z.IPNum}
	if z.Nextduedate > 0 {
		t := time.Unix(int64(z.Nextduedate), 0)
		h.ExpiresAt = &t
	}
	for _, o := range z.ConfigOption {
		v := firstInt(string(o.Value))
		switch optionKind(0, o.Name) {
		case "cpu":
			h.CPU = v
		case "memory":
			h.MemoryMB = v
			if strings.Contains(strings.ToUpper(string(o.Value)), "G") {
				h.MemoryMB = v * 1024
			}
		case "bandwidth":
			h.Bandwidth = v
		case "disk":
			h.DataDiskGB = v
		case "sysdisk":
			h.DiskGB = v
		}
	}
	return h, nil
}

func invoiceFrom(env *envelope) string {
	var d struct {
		InvoiceID flexStr `json:"invoiceid"`
	}
	if env != nil {
		json.Unmarshal(env.Data, &d)
	}
	return string(d.InvoiceID)
}

func (c *Client) UseAddonInvoice(save func(context.Context, string) error) { c.saveAddon = save }

func (c *Client) payInvoiceFrom(ctx context.Context, env *envelope) error {
	id := invoiceFrom(env)
	if id == "" {
		return nil
	}
	if c.saveAddon != nil {
		if err := c.saveAddon(ctx, id); err != nil {
			return err
		}
	}
	_, err := c.pay(ctx, id)
	return err
}

func (c *Client) Renew(ctx context.Context, hostID, cycle string) error {
	if c.legacy() {
		return c.legacyRenew(ctx, hostID, cycle)
	}
	id := c.renewInvoice
	if id == "" {
		env, err := c.call(ctx, http.MethodPost, "/v1/hosts/"+hostID+"/renew", url.Values{"billingcycle": {cycle}, "id": {hostID}}, nil)
		if err != nil {
			return err
		}
		id = invoiceFrom(env)
		if id == "" {
			return nil
		}
		if c.saveRenew != nil {
			if err := c.saveRenew(ctx, id); err != nil {
				return fmt.Errorf("保存上游续费账单失败，已停止付款: %w", err)
			}
		}
	}
	if c.markPaying != nil {
		if err := c.markPaying(ctx); err != nil {
			return err
		}
	}
	_, err := c.pay(ctx, id)
	if classifyCheckout(nil, err) == checkoutRejected {
		return fmt.Errorf("%w: %w", ErrInvoiceUnpaid, err)
	}
	return err
}

func (c *Client) Terminate(ctx context.Context, hostID string) error {
	if c.legacy() {
		return c.legacyTerminate(ctx, hostID)
	}
	_, err := c.call(ctx, http.MethodPost, "/v1/hosts/"+hostID+"/cancel", url.Values{"type": {"Immediate"}, "reason": {"下游退订"}}, nil)
	return err
}

func (c *Client) module(ctx context.Context, method, hostID, fn string, body any, out any) error {
	_, err := c.call(ctx, method, "/v1/hosts/"+hostID+"/module/"+fn, body, out)
	if err != nil && is406(err) {
		return c.notReady(ctx, hostID, err)
	}
	return err
}

func is406(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == 406 {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "406")
}

// notReady checks host details before deciding a 406 means the host is gone.
// Pending and any other live state stay operable later: 主机尚未开通，暂不能操作.
func (c *Client) notReady(ctx context.Context, hostID string, err error) error {
	h, herr := c.Host(ctx, hostID)
	if herr != nil {
		if errors.Is(herr, ErrHostGone) {
			return herr
		}
		return errors.New("主机尚未开通，暂不能操作")
	}
	switch h.Status {
	case "deleted", "cancelled":
		return fmt.Errorf("%w", ErrHostGone)
	default:
		if err != nil && h.Status == "active" {
			return err
		}
		return errors.New("主机尚未开通，暂不能操作")
	}
}

func (c *Client) Power(ctx context.Context, hostID, action string) error {
	switch action {
	case PowerOn, PowerOff, PowerReboot, PowerHardOff, PowerHardReboot:
	default:
		return fmt.Errorf("未知电源操作 %s", action)
	}
	if c.legacy() {
		return c.legacyPower(ctx, hostID, action)
	}
	return c.module(ctx, http.MethodPut, hostID, action, nil, nil)
}

func (c *Client) PowerDetail(ctx context.Context, hostID string) (string, string, error) {
	if c.legacy() {
		return c.legacyPowerDetail(ctx, hostID)
	}
	var raw json.RawMessage
	if err := c.module(ctx, http.MethodGet, hostID, "status", url.Values{"type": {"host"}}, &raw); err != nil {
		return "", "", err
	}
	var v any
	if len(raw) > 0 {
		json.Unmarshal(raw, &v)
	}
	st, des := ParseProvisionPower(v)
	return st, des, nil
}

func (c *Client) Status(ctx context.Context, hostID string) (string, error) {
	st, des, err := c.PowerDetail(ctx, hostID)
	if err != nil {
		return "", err
	}
	return MapUpstreamPower(st, des).Status, nil
}

func (c *Client) OSList(ctx context.Context, hostID string) ([]OS, error) {
	if c.legacy() {
		return c.legacyOSList(ctx, hostID)
	}
	var d struct {
		OS []struct {
			ID    flexStr `json:"os_id"`
			Name  string  `json:"name"`
			Group string  `json:"group_name"`
		} `json:"os"`
	}
	if err := c.module(ctx, http.MethodGet, hostID, "reinstall", nil, &d); err != nil {
		return nil, err
	}
	out := []OS{}
	for _, o := range d.OS {
		fam := o.Group
		if fam == "" {
			if fields := strings.Fields(o.Name); len(fields) > 0 {
				fam = fields[0]
			}
		}
		out = append(out, OS{ID: string(o.ID), Family: fam, Name: o.Name, Version: o.Name})
	}
	return out, nil
}

func (c *Client) Reinstall(ctx context.Context, hostID, osID, password string) error {
	if err := checkHostPassword(password); err != nil {
		return err
	}
	if c.legacy() {
		return c.legacyReinstall(ctx, hostID, osID, password)
	}
	form := url.Values{"os_id": {osID}}
	if password != "" {
		form.Set("password", password)
	}
	return c.module(ctx, http.MethodPut, hostID, "reinstall", form, nil)
}

func (c *Client) ResetPassword(ctx context.Context, hostID, password string) error {
	if err := checkHostPassword(password); err != nil {
		return err
	}
	if c.legacy() {
		return c.legacyResetPassword(ctx, hostID, password)
	}
	return c.module(ctx, http.MethodPut, hostID, "repassword", url.Values{"password": {password}}, nil)
}

func (c *Client) VNC(ctx context.Context, hostID string) (*VNCInfo, error) {
	if c.legacy() {
		return c.legacyVNC(ctx, hostID)
	}
	var d struct {
		URL      string `json:"url"`
		Password string `json:"password"`
	}
	if err := c.module(ctx, http.MethodGet, hostID, "vnc", nil, &d); err != nil {
		return nil, err
	}
	return c.vncInfo(d.URL, d.Password), nil
}

func (c *Client) vncInfo(page, password string) *VNCInfo {
	info := &VNCInfo{PageURL: page, Password: password}
	if strings.HasPrefix(page, "ws://") || strings.HasPrefix(page, "wss://") {
		info.WebsocketURL, info.PageURL = page, ""
	} else if page != "" && !strings.HasPrefix(page, "http") {
		info.PageURL = c.cred.BaseURL + "/" + strings.TrimLeft(page, "/")
	}
	return info
}

func (c *Client) Rescue(ctx context.Context, hostID string, enable bool, password string) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if cloud {
		return c.cloudRescue(ctx, hostID, enable, password)
	}
	if c.legacy() {
		return c.legacyRescue(ctx, hostID, enable)
	}
	if !enable {
		fn, kind, err := c.findFunc(ctx, hostID, "exit_rescue")
		if err != nil {
			return err
		}
		if fn == "" {
			return fmt.Errorf("%w: 文档没有退出救援的接口", ErrNotSupported)
		}
		return c.callFunc(ctx, hostID, fn, kind, nil, nil)
	}
	id := "1"
	if strings.Contains(strings.ToLower(password), "windows") {
		id = "2"
	}
	return c.module(ctx, http.MethodPut, hostID, "rescue", url.Values{"rescue_id": {id}}, nil)
}

func (c *Client) ISOs(ctx context.Context, hostID string) ([]ISO, error) {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return nil, err
	} else if cloud {
		return c.cloudISOs(ctx, hostID)
	}
	fn, kind, err := c.findFunc(ctx, hostID, "iso_list", "iso")
	if err != nil {
		return nil, err
	}
	if fn == "" {
		return nil, fmt.Errorf("%w: 上游模块未提供 ISO 列表", ErrNotSupported)
	}
	var d struct {
		List []struct {
			ID   flexStr `json:"id"`
			Name string  `json:"name"`
		} `json:"list"`
	}
	if err := c.callFunc(ctx, hostID, fn, kind, nil, &d); err != nil {
		return nil, err
	}
	out := []ISO{}
	for _, i := range d.List {
		out = append(out, ISO{ID: string(i.ID), Name: i.Name})
	}
	return out, nil
}

func (c *Client) MountISO(ctx context.Context, hostID, isoID string) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if cloud {
		return c.cloudMountISO(ctx, hostID, isoID)
	}
	name := "mount_iso"
	form := url.Values{"iso": {isoID}}
	if isoID == "" {
		name = "unmount_iso"
		form = nil
	}
	fn, kind, err := c.findFunc(ctx, hostID, name)
	if err != nil {
		return err
	}
	if fn == "" {
		return fmt.Errorf("%w: 上游模块未提供 %s", ErrNotSupported, name)
	}
	return c.callFunc(ctx, hostID, fn, kind, form, nil)
}

func (c *Client) SetBootOrder(ctx context.Context, hostID, order string) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if cloud {
		return c.cloudSetBoot(ctx, hostID, order)
	}
	fn, kind, err := c.findFunc(ctx, hostID, "boot_order", "boot")
	if err != nil {
		return err
	}
	if fn == "" {
		return fmt.Errorf("%w: 上游模块未提供启动项", ErrNotSupported)
	}
	return c.callFunc(ctx, hostID, fn, kind, url.Values{"order": {order}}, nil)
}

func (c *Client) Monitor(ctx context.Context, hostID, metric string, start, end time.Time) ([]MetricPoint, error) {
	pts, _, err := c.MonitorChart(ctx, hostID, metric, start, end)
	return pts, err
}

// MonitorChart reads GET /provision/chart/:id for the frontend API, or the v1
// module charts route. type is cpu, memory, disk, or flow (our "net").
// start and end are milliseconds. The returned unit is what the chart should display.
func (c *Client) MonitorChart(ctx context.Context, hostID, metric string, start, end time.Time) ([]MetricPoint, string, error) {
	q := url.Values{
		"type":  {metric},
		"start": {strconv.FormatInt(start.UnixMilli(), 10)},
		"end":   {strconv.FormatInt(end.UnixMilli(), 10)},
	}
	var d struct {
		Unit string          `json:"unit"`
		List json.RawMessage `json:"list"`
	}
	var err error
	if c.legacy() {
		if metric == "net" {
			q.Set("type", "flow")
		}
		_, err = c.call(ctx, http.MethodGet, "/provision/chart/"+hostID, q, &d)
	} else {
		err = c.module(ctx, http.MethodGet, hostID, "charts", q, &d)
	}
	if err != nil {
		return nil, "", err
	}
	pts, unit := chartSeries(metric, d.Unit, d.List)
	return pts, unit, nil
}

func chartPoints(metric string, list []map[string]any) []MetricPoint {
	out := make([]MetricPoint, 0, len(list))
	for _, row := range list {
		p := MetricPoint{V: map[string]float64{}}
		for k, v := range row {
			f := asFloat(v)
			if k == "time" {
				p.T = chartTime(v)
				continue
			}
			if k == "value" {
				switch metric {
				case "disk":
					p.V["read"] = f
				case "net":
					p.V["in"] = f
				default:
					p.V[metric] = f
				}
				continue
			}
			p.V[k] = f
		}
		out = append(out, p)
	}
	return out
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

// chartTime accepts unix seconds, unix milliseconds, and "2006-01-02 15:04:05".
func chartTime(v any) int64 {
	switch x := v.(type) {
	case float64:
		return unixSeconds(x)
	case json.Number:
		f, _ := x.Float64()
		return unixSeconds(f)
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return unixSeconds(f)
		}
		for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", time.RFC3339, "2006-01-02T15:04:05"} {
			if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
				return t.Unix()
			}
		}
	}
	return 0
}

func unixSeconds(f float64) int64 {
	if f > 1e12 {
		return int64(f / 1000)
	}
	return int64(f)
}

func (c *Client) Logs(ctx context.Context, hostID string) ([]HostLog, error) {
	// Host logs are specified only on the v1 catalog: GET /v1/hosts/:id/logs.
	path := "/v1/hosts/" + hostID + "/logs"
	q := url.Values{"page": {"1"}, "limit": {"50"}}
	var d struct {
		List []struct {
			ID          flexStr `json:"id"`
			User        string  `json:"user"`
			Description string  `json:"description"`
			IP          string  `json:"ipaddr"`
			Created     int64   `json:"create_time"`
		} `json:"list"`
	}
	if _, err := c.call(ctx, http.MethodGet, path, q, &d); err != nil {
		return nil, err
	}
	out := []HostLog{}
	for _, row := range d.List {
		out = append(out, HostLog{ID: string(row.ID), User: row.User, Detail: row.Description, IP: row.IP, Time: time.Unix(row.Created, 0)})
	}
	return out, nil
}

func (c *Client) Addon(ctx context.Context, hostID, kind string, qty int) error {
	if kind == "change_ip" {
		fn, how, err := c.findFunc(ctx, hostID, "change_ip")
		if err != nil {
			return err
		}
		if fn == "" {
			return fmt.Errorf("%w: 上游模块未提供更换 IP", ErrNotSupported)
		}
		return c.callFunc(ctx, hostID, fn, how, nil, nil)
	}
	if c.legacy() {
		return c.legacyAddon(ctx, hostID, kind, qty)
	}
	var page struct {
		Host []struct {
			ID         flexStr `json:"id"`
			Name       string  `json:"option_name"`
			Type       int     `json:"option_type"`
			Qty        int     `json:"qty"`
			QtyMinimum int     `json:"qty_minimum"`
		} `json:"host"`
	}
	if _, err := c.call(ctx, http.MethodGet, "/v1/hosts/"+hostID+"/actions/upgradeconfig", nil, &page); err != nil {
		return err
	}
	var picked *struct {
		ID         flexStr
		Qty        int
		QtyMinimum int
	}
	for _, o := range page.Host {
		if !upgradeMatch(kind, o.Type, o.Name) {
			continue
		}
		picked = &struct {
			ID         flexStr
			Qty        int
			QtyMinimum int
		}{o.ID, o.Qty, o.QtyMinimum}
		break
	}
	if picked == nil {
		return fmt.Errorf("上游没有可升降级的%s配置项", kind)
	}
	next := picked.Qty + qty
	if next < picked.QtyMinimum {
		next = picked.QtyMinimum
	}
	body, _ := json.Marshal(map[string]any{string(picked.ID): next})
	if _, err := c.call(ctx, http.MethodPost, "/v1/hosts/"+hostID+"/actions/upgradeconfig", url.Values{"configoption": {string(body)}, "id": {hostID}}, nil); err != nil {
		return err
	}
	env, err := c.call(ctx, http.MethodPost, "/v1/hosts/"+hostID+"/actions/upgradeconfig/checkout", url.Values{"id": {hostID}}, nil)
	if err != nil {
		return err
	}
	return c.payInvoiceFrom(ctx, env)
}

func upgradeMatch(kind string, typ int, name string) bool {
	switch kind {
	case "bandwidth":
		return optionKind(typ, name) == "bandwidth" || strings.Contains(name, "带宽")
	case "ip":
		return optionKind(typ, name) == "ip" || strings.Contains(strings.ToLower(name), "ip")
	case "disk":
		return strings.Contains(name, "数据盘") || optionKind(typ, name) == "disk"
	}
	return false
}

func (c *Client) findFunc(ctx context.Context, hostID string, names ...string) (string, string, error) {
	if c.legacy() {
		h, err := c.legacyHost(ctx, hostID)
		if err != nil {
			return "", "", err
		}
		// Frontend panels list buttons on /host/details. Do not call GET /v1/hosts/:id/module; that route is HTML on the frontend panel.
		if h.ActionsSet {
			want := map[string]bool{}
			for _, n := range names {
				want[n] = true
			}
			for _, a := range h.Actions {
				if want[a] {
					return a, "default", nil
				}
			}
			return "", "", nil
		}
	}
	c.sess.mu.Lock()
	list := c.funcs[hostID]
	c.sess.mu.Unlock()
	if list == nil {
		var raw json.RawMessage
		if _, err := c.call(ctx, http.MethodGet, "/v1/hosts/"+hostID+"/module", nil, &raw); err != nil {
			if c.legacy() {
				return "", "", nil
			}
			return "", "", err
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) > 0 && raw[0] == '[' {
			json.Unmarshal(raw, &list)
		} else {
			var wrap struct {
				List []modFunc `json:"list"`
			}
			json.Unmarshal(raw, &wrap)
			list = wrap.List
		}
		c.sess.mu.Lock()
		if c.funcs == nil {
			c.funcs = map[string][]modFunc{}
		}
		c.funcs[hostID] = list
		c.sess.mu.Unlock()
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	for _, f := range list {
		if want[f.Function] {
			return f.Function, f.Type, nil
		}
	}
	return "", "", nil
}

func (c *Client) callFunc(ctx context.Context, hostID, fn, kind string, form url.Values, out any) error {
	if kind == "legacy" {
		form = cloneValues(form)
		form.Set("id", hostID)
		form.Set("func", fn)
		_, err := c.call(ctx, http.MethodPost, "/provision/custom/"+hostID, form, out)
		return err
	}
	if kind == "custom" {
		q := cloneValues(form)
		q.Set("key", fn)
		_, err := c.call(ctx, http.MethodGet, "/v1/hosts/"+hostID+"/module/custom", q, out)
		return err
	}
	method := http.MethodPut
	if form == nil && (fn == "iso_list" || fn == "iso" || fn == "security_groups" || fn == "security_group") {
		method = http.MethodGet
	}
	if form == nil {
		form = url.Values{}
	}
	return c.module(ctx, method, hostID, fn, form, out)
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, xs := range v {
		out[k] = append([]string{}, xs...)
	}
	return out
}

func (c *Client) sgBase(ctx context.Context, hostID string) (string, error) {
	fn, kind, err := c.findFunc(ctx, hostID, "security_groups", "security_group")
	if err != nil {
		return "", err
	}
	if fn == "" {
		return "", fmt.Errorf("%w: 上游模块未提供安全组", ErrNotSupported)
	}
	if kind == "custom" || kind == "legacy" {
		return "custom:" + fn, nil
	}
	return "/v1/hosts/" + hostID + "/module/" + fn, nil
}

func (c *Client) SecurityGroups(ctx context.Context, hostID string) ([]SecurityGroup, error) {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return nil, err
	} else if cloud {
		return c.cloudSecurityGroups(ctx, hostID)
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return nil, err
	}
	var d struct {
		List []struct {
			ID     flexStr `json:"id"`
			Name   string  `json:"name"`
			Remark string  `json:"remark"`
		} `json:"list"`
	}
	if strings.HasPrefix(base, "custom:") {
		if err := c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", nil, &d); err != nil {
			return nil, err
		}
	} else if _, err := c.call(ctx, http.MethodGet, base, nil, &d); err != nil {
		return nil, err
	}
	out := []SecurityGroup{}
	for _, g := range d.List {
		out = append(out, SecurityGroup{ID: string(g.ID), Name: g.Name, Remark: g.Remark})
	}
	return out, nil
}

func (c *Client) CreateSecurityGroup(ctx context.Context, hostID string, g SecurityGroup) (string, error) {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return "", err
	} else if cloud {
		return c.cloudCreateGroup(ctx, hostID, g)
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return "", err
	}
	var d struct {
		ID flexStr `json:"id"`
	}
	form := url.Values{"name": {panelText(g.Name, 32)}, "remark": {panelText(g.Remark, 60)}}
	if strings.HasPrefix(base, "custom:") {
		err = c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", form, &d)
	} else {
		_, err = c.call(ctx, http.MethodPost, base, form, &d)
	}
	return string(d.ID), err
}

func (c *Client) UpdateSecurityGroup(ctx context.Context, hostID string, g SecurityGroup) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if cloud {
		return ErrNotSupported
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return err
	}
	form := url.Values{"name": {panelText(g.Name, 32)}, "remark": {panelText(g.Remark, 60)}, "group_id": {g.ID}}
	if strings.HasPrefix(base, "custom:") {
		return c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", form, nil)
	}
	_, err = c.call(ctx, http.MethodPut, base+"/"+url.PathEscape(g.ID), form, nil)
	return err
}

func (c *Client) DeleteSecurityGroup(ctx context.Context, hostID, groupID string) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if cloud {
		_, err := c.cloudFn(ctx, hostID, "delSecurityGroup", url.Values{"id": {groupID}})
		return err
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return err
	}
	if strings.HasPrefix(base, "custom:") {
		return c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", url.Values{"group_id": {groupID}, "delete": {"1"}}, nil)
	}
	_, err = c.call(ctx, http.MethodDelete, base+"/"+url.PathEscape(groupID), nil, nil)
	return err
}

func (c *Client) SecurityRules(ctx context.Context, hostID, groupID string) ([]SecurityRule, error) {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return nil, err
	} else if cloud {
		return c.cloudRules(ctx, hostID, groupID)
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return nil, err
	}
	var d struct {
		List []struct {
			ID          flexStr `json:"id"`
			Direction   string  `json:"direction"`
			Protocol    string  `json:"protocol"`
			Port        string  `json:"port"`
			IP          string  `json:"ip"`
			Action      string  `json:"action"`
			Priority    int     `json:"priority"`
			Description string  `json:"description"`
		} `json:"list"`
	}
	if strings.HasPrefix(base, "custom:") {
		err = c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", url.Values{"group_id": {groupID}}, &d)
	} else {
		_, err = c.call(ctx, http.MethodGet, base+"/"+url.PathEscape(groupID)+"/rules", nil, &d)
	}
	if err != nil {
		return nil, err
	}
	out := []SecurityRule{}
	for _, r := range d.List {
		out = append(out, SecurityRule{ID: string(r.ID), Direction: r.Direction, Protocol: r.Protocol, Port: r.Port,
			CIDR: r.IP, Action: r.Action, Priority: r.Priority, Remark: r.Description})
	}
	return out, nil
}

func ruleForm(r SecurityRule) url.Values {
	return url.Values{"direction": {r.Direction}, "protocol": {r.Protocol}, "port": {r.Port}, "ip": {r.CIDR},
		"action": {r.Action}, "priority": {strconv.Itoa(r.Priority)}, "description": {panelText(r.Remark, 60)}, "rule_id": {r.ID}}
}

func (c *Client) CreateSecurityRule(ctx context.Context, hostID, groupID string, r SecurityRule) (string, error) {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return "", err
	} else if cloud {
		return c.cloudCreateRule(ctx, hostID, groupID, r)
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return "", err
	}
	var d struct {
		ID flexStr `json:"id"`
	}
	form := ruleForm(r)
	form.Set("group_id", groupID)
	if strings.HasPrefix(base, "custom:") {
		err = c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", form, &d)
	} else {
		_, err = c.call(ctx, http.MethodPost, base+"/"+url.PathEscape(groupID)+"/rules", form, &d)
	}
	return string(d.ID), err
}

func (c *Client) UpdateSecurityRule(ctx context.Context, hostID, groupID string, r SecurityRule) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if cloud {
		return ErrNotSupported
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return err
	}
	form := ruleForm(r)
	form.Set("group_id", groupID)
	if strings.HasPrefix(base, "custom:") {
		return c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", form, nil)
	}
	_, err = c.call(ctx, http.MethodPut, base+"/"+url.PathEscape(groupID)+"/rules/"+url.PathEscape(r.ID), form, nil)
	return err
}

func (c *Client) DeleteSecurityRule(ctx context.Context, hostID, groupID, ruleID string) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if cloud {
		return c.cloudDeleteRule(ctx, hostID, groupID, ruleID)
	}
	base, err := c.sgBase(ctx, hostID)
	if err != nil {
		return err
	}
	if strings.HasPrefix(base, "custom:") {
		return c.callFunc(ctx, hostID, strings.TrimPrefix(base, "custom:"), "custom", url.Values{"group_id": {groupID}, "rule_id": {ruleID}, "delete": {"1"}}, nil)
	}
	_, err = c.call(ctx, http.MethodDelete, base+"/"+url.PathEscape(groupID)+"/rules/"+url.PathEscape(ruleID), nil, nil)
	return err
}
