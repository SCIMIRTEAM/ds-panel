package mofang

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
)

var (
	ErrResponse     = errors.New("invalid member API response")
	errAuth         = errors.New("member API authentication failed")
	ErrMissing      = errors.New("member API route missing")
	ErrHTTPMissing  = fmt.Errorf("HTTP 404: %w", ErrMissing)
	ErrMethod       = errors.New("member API method unavailable")
	errBusinessAuth = fmt.Errorf("business status: %w", errAuth)
	errRejected     = errors.New("member API rejected request")
)

// Object keeps numeric IDs and prices lossless across API variants.
type Object map[string]any

func Obj(v any) Object {
	switch x := v.(type) {
	case Object:
		return x
	case map[string]any:
		return x
	}
	return nil
}
func Text(v any) string {
	switch x := v.(type) {
	case json.Number:
		return string(x)
	case string:
		return strings.TrimSpace(x)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}
func (o Object) Value(keys ...string) any {
	for _, k := range keys {
		if v := o[k]; v != nil && v != "" {
			return v
		}
	}
	return nil
}
func (o Object) Str(keys ...string) string {
	for _, k := range keys {
		if s := Text(o[k]); s != "" {
			return s
		}
	}
	return ""
}
func (o Object) Flag(keys ...string) bool {
	switch strings.ToLower(o.Str(keys...)) {
	case "true", "1", "yes":
		return true
	}
	return false
}
func (o Object) Unix(key string) int64 {
	n, err := strconv.ParseInt(o.Str(key), 10, 64)
	if err != nil || n < 1 || n > 253402300799 {
		return 0
	}
	return n
}
func (o Object) Int(keys ...string) int {
	n, err := strconv.ParseInt(o.Str(keys...), 10, 32)
	if err != nil {
		return 0
	}
	return int(n)
}
func (o Object) Data() Object {
	if d := Obj(o["data"]); d != nil {
		return d
	}
	return o
}
func (o Object) Rows(keys ...string) []any {
	for _, src := range []Object{o, o.Data()} {
		for _, k := range keys {
			if a, ok := src[k].([]any); ok {
				return a
			}
		}
	}
	a, _ := o["data"].([]any)
	return a
}

type Client struct {
	UnsupportedOperations
	Plugin     string
	Load       Loader
	Proxy      *platform.OutboundProxy
	sessions   sync.Map
	operations sync.Map
}

func (c *Client) Version() string { return c.Plugin + "/v1" }
func (c *Client) Capabilities(context.Context, upstream.AccountRef) (upstream.CapabilitySet, error) {
	return Capabilities(c.Plugin), nil
}

type cachedLogin struct {
	sync.Mutex
	generation  uint64
	version     int64
	endpoint    platform.EndpointPolicy
	token, mode string
	until       time.Time
}

type Session struct {
	client  *Client
	account Account
	login   *cachedLogin
	Mode    string
}

func (c *Client) Open(ctx context.Context, id string) (*Session, error) {
	a, err := c.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.Normalize(c.Plugin) || a.Credentials.APISecret == "" {
		return nil, upstream.ErrNoAdapter
	}
	if _, err := platform.ValidateEndpointPolicy(a.Endpoint, c.Proxy.Environment); err != nil {
		return nil, err
	}
	entry, _ := c.sessions.LoadOrStore(id, &cachedLogin{})
	s := &Session{client: c, account: a, login: entry.(*cachedLogin)}
	_, s.Mode, _, err = s.authenticate(ctx)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Session) Gateway() string {
	if s.account.Gateway != "" {
		return s.account.Gateway
	}
	return "credit"
}

func (s *Session) WithSecurityVerification(body Object) Object {
	if v := s.account.Credentials.OperatePassword; v != "" {
		body["security_verify_method"] = "operate_password"
		body["security_verify_value"] = v
	}
	return body
}

func (s *Session) WithOperatePassword(body Object) Object {
	if v := s.account.Credentials.OperatePassword; v != "" {
		body["client_operate_password"] = v
	}
	return body
}

func (s *Session) authenticate(ctx context.Context) (string, string, uint64, error) {
	l := s.login
	l.Lock()
	defer l.Unlock()
	a := s.account
	if l.version == a.Version && l.endpoint == a.Endpoint && l.token != "" && time.Now().Before(l.until) {
		return l.token, l.mode, l.generation, nil
	}
	mode := a.APIMode
	var res Object
	var err error
	if s.client.Plugin == V10 {
		mode = "v10"
		res, err = s.send(ctx, "/api/v1/auth", nil, Object{"username": a.Username, "password": a.Credentials.APISecret}, "")
	} else {
		if mode != "v1" {
			res, err = s.send(ctx, "/zjmf_api_login", nil, Object{"username": a.Username, "password": a.Credentials.APISecret}, "")
			if mode == "auto" && errors.Is(err, ErrMissing) {
				mode = "v1"
			} else {
				mode = "legacy"
			}
		}
		if mode == "v1" {
			res, err = s.send(ctx, "/v1/login_api", nil, url.Values{"account": {a.Username}, "password": {a.Credentials.APISecret}}, "")
		}
	}
	if err != nil {
		return "", "", 0, errAuth
	}
	token := res.Data().Str("jwt")
	if token == "" && mode != "v10" {
		token = res.Str("jwt")
	}
	if token == "" || len(token) > 16384 || strings.ContainsAny(token, "\r\n\x00") {
		return "", "", 0, errAuth
	}
	l.generation++
	l.token, l.mode, l.version, l.endpoint, l.until = token, mode, a.Version, a.Endpoint, time.Now().Add(100*time.Minute)
	return token, mode, l.generation, nil
}

func (s *Session) Get(ctx context.Context, path string, q url.Values) (Object, error) {
	return s.call(ctx, path, q, nil)
}
func (s *Session) Post(ctx context.Context, path string, body Object) (Object, error) {
	return s.call(ctx, path, nil, body)
}
func (s *Session) call(ctx context.Context, path string, q url.Values, body any) (Object, error) {
	scheme := "JWT "
	if s.Mode == "v10" {
		path = "/console/v1" + path
		scheme = "Bearer "
	}
	for attempt := range 2 {
		token, mode, generation, err := s.authenticate(ctx)
		if err != nil || mode != s.Mode {
			return nil, errAuth
		}
		if attempt > 0 && body != nil {
			if f, ok := ctx.Value(flowKey{}).(*Flow); ok && !f.Mark(ctx, f.Step) {
				return nil, ErrResponse
			}
		}
		result, err := s.send(ctx, path, q, body, scheme+token)
		if err == nil && body == nil {
			// Only catalog text is exported verbatim. Remove any credentials
			// echoed by a misconfigured upstream before extracting that text.
			redactText(map[string]any(result), "", []string{token, s.account.Credentials.APISecret, s.account.Credentials.OperatePassword})
		}
		if !errors.Is(err, errAuth) {
			return result, err
		}
		s.login.Lock()
		if s.login.generation == generation {
			s.login.token = ""
		}
		s.login.Unlock()
		// A business 401 may arrive after a mutation. Refresh for read-only
		// reconciliation, but never replay that write.
		if body != nil && errors.Is(err, errBusinessAuth) {
			if attempt == 0 {
				_, _, _, _ = s.authenticate(ctx)
			}
			return nil, ErrResponse
		}
	}
	return nil, errAuth
}

func (s *Session) send(ctx context.Context, path string, q url.Values, body any, auth string) (Object, error) {
	req := platform.OutboundRequest{Endpoint: s.account.Endpoint, Method: http.MethodGet, Path: path, Query: q,
		Headers: map[string]string{}, AuthHeaderName: "Authorization", AuthHeaderValue: auth, Timeout: time.Duration(s.account.TimeoutSeconds) * time.Second}
	if s.client.Plugin == Finance {
		base, err := platform.ValidateEndpointPolicy(req.Endpoint, s.client.Proxy.Environment)
		if err != nil {
			return nil, err
		}
		origin := base.Scheme + "://" + base.Host
		req.Headers["Origin"], req.Headers["Referer"] = origin, origin+"/"
	}
	if body != nil {
		req.Method = http.MethodPost
		if form, ok := body.(url.Values); ok {
			req.Headers["Content-Type"] = "application/x-www-form-urlencoded"
			req.Body = []byte(form.Encode())
		} else {
			raw, err := json.Marshal(body)
			if err != nil {
				return nil, ErrResponse
			}
			req.Body = raw
		}
		defer clear(req.Body)
	}
	resp, err := s.client.Proxy.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	defer clear(resp.Body)
	switch resp.StatusCode {
	case 401:
		return nil, errAuth
	case 404:
		return nil, ErrHTTPMissing
	case 405:
		return nil, ErrMethod
	}
	if resp.StatusCode == 400 || resp.StatusCode == 403 || resp.StatusCode == 422 {
		var rejected Object
		dec := json.NewDecoder(bytes.NewReader(resp.Body))
		dec.UseNumber()
		if json.Valid(resp.Body) && dec.Decode(&rejected) == nil && rejected != nil {
			if code := rejected.Int("status"); code >= 400 && code < 500 && code != 401 && code != 404 {
				return nil, errRejected
			}
		}
		return nil, ErrResponse
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, ErrResponse
	}
	var result Object
	dec := json.NewDecoder(bytes.NewReader(resp.Body))
	dec.UseNumber()
	if !json.Valid(resp.Body) || dec.Decode(&result) != nil || result == nil {
		return nil, ErrResponse
	}
	switch strings.ToLower(result.Str("status")) {
	case "401":
		return nil, errBusinessAuth
	case "404":
		return nil, ErrMissing
	case "1001":
		if s.Mode == "v1" && strings.HasPrefix(path, "/v1/invoices/") && strings.HasSuffix(path, "/fund") {
			return result, nil
		}
	case "200", "201", "success":
		return result, nil
	case "":
		if body == nil || auth == "" && (result.Str("jwt") != "" || result.Data().Str("jwt") != "") {
			return result, nil
		}
	}
	if result.Int("status") >= 400 && result.Int("status") < 500 {
		return nil, errRejected
	}
	return nil, ErrResponse
}

func redactText(v any, key string, secrets []string) any {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			x[k] = redactText(child, k, secrets)
		}
	case []any:
		for i, child := range x {
			x[i] = redactText(child, key, secrets)
		}
	case string:
		switch key {
		case "name", "product_name", "description", "desc", "product_description", "group_name", "product_group_name", "region", "area", "location", "option_name", "optionname", "label", "os_name", "image_name", "title", "value", "option_value", "default_value", "default", "systems", "os_list", "images", "image", "os", "image_list", "config_groups", "configoption", "config_options", "configoptions", "config_option", "option", "options", "sub", "suboptions", "sub_options", "sub_options_list", "sub_option", "children", "list", "os_groups", "image_groups":
			for _, secret := range secrets {
				if secret != "" {
					x = strings.ReplaceAll(x, secret, "＊＊＊")
				}
			}
			return x
		}
	}
	return v
}

// PayInvoice uses the legacy route only for an explicit HTTP route miss.
// A business status, transport failure or invalid page is never a fallback signal.
func (s *Session) PayInvoice(ctx context.Context, id string) (Object, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return nil, ErrResponse
	}
	if s.Mode == "v1" {
		return s.call(ctx, "/v1/invoices/"+id+"/fund", nil, url.Values{"id": {id}})
	}
	res, err := s.Post(ctx, "/apply_credit", Object{"invoiceid": n, "use_credit": 1, "enough": 1})
	if !errors.Is(err, ErrHTTPMissing) && !errors.Is(err, ErrMethod) {
		return res, err
	}
	f, ok := ctx.Value(flowKey{}).(*Flow)
	if !ok || !f.Mark(ctx, "paying") {
		return nil, ErrResponse
	}
	return s.Post(ctx, "/invoice/pay", Object{"invoice_id": id, "gateway": "credit", "use_credit": 1})
}
