package httpapi

import (
	"crypto/rand"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/install"
	"ds-panel/web"
)

const origin = "http://127.0.0.1:8080"

func local(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:52500"
	r.Header.Set("Origin", origin)
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return r
}

func config(t *testing.T) Config {
	t.Helper()
	root := t.TempDir()
	store := install.Store{Data: filepath.Join(root, "data"), KeyFile: filepath.Join(root, "root.key")}
	access, err := ParseAccess(origin, "")
	if err != nil {
		t.Fatal(err)
	}
	return Config{Gate: install.NewGate(store), Access: access}
}

func call(handler http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestTransportAndOrigin(t *testing.T) {
	for _, item := range [][2]string{{"http://example.invalid", ""}, {"https://example.invalid", ""}, {"https://example.invalid", "0.0.0.0/0"}, {origin, "127.0.0.1"}} {
		if _, err := ParseAccess(item[0], item[1]); err == nil {
			t.Error("accepted unsafe origin")
		}
	}
	h := New(config(t))
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:80"; r.Header.Set("X-Forwarded-Proto", "https") },
		func(r *http.Request) { r.Header.Set("Origin", "https://example.invalid") },
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Host = "example.invalid" },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		r := local("POST", prefix+"claim", "")
		change(r)
		if w := call(h, r); w.Code != 403 {
			t.Fatal("accepted untrusted request")
		}
	}
	proxy, err := ParseAccess("https://panel.example.invalid", "192.0.2.5")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "https://panel.example.invalid/install", nil)
	r.RemoteAddr = "192.0.2.5:8080"
	if proxy.allowed(r) {
		t.Fatal("missing proxy scheme")
	}
	r.Header.Set("X-Forwarded-Proto", "https")
	if !proxy.allowed(r) {
		t.Fatal("trusted proxy denied")
	}
	r.RemoteAddr = "192.0.2.6:8080"
	if proxy.allowed(r) {
		t.Fatal("untrusted peer accepted")
	}
}

func TestExplicitClaim(t *testing.T) {
	c := config(t)
	h := New(c)
	if w := call(h, local("POST", prefix+"claim", "code="+rand.Text())); w.Code != 403 {
		t.Fatal("open before init")
	}
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if w := call(h, local("GET", "/", "")); w.Code != 307 || w.Header().Get("Location") != "/install" {
		t.Fatal("no wizard")
	}
	form := url.Values{"code": {code}}.Encode()
	if w := call(h, local("POST", prefix+"claim", form)); w.Code != 403 {
		t.Fatal("claim without CSRF")
	}
	ready := call(h, local("GET", prefix+"status", ""))
	var state map[string]string
	if json.Unmarshal(ready.Body.Bytes(), &state) != nil || state["claimCsrf"] == "" {
		t.Fatal("no claim CSRF")
	}
	claim := func(body string) *http.Request {
		r := local("POST", prefix+"claim", body)
		r.AddCookie(ready.Result().Cookies()[0])
		r.Header.Set("X-CSRF-Token", state["claimCsrf"])
		return r
	}
	for _, r := range []*http.Request{local("GET", prefix+"claim?"+form, ""), claim(""), claim(form + "&extra=1")} {
		w := call(h, r)
		if w.Code < 400 || strings.Contains(w.Body.String(), code) {
			t.Fatal("accepted or disclosed unexpected input")
		}
	}
	w := call(h, claim(form))
	if w.Code != 200 || strings.Contains(w.Body.String(), code) {
		t.Fatal("claim failed or echoed code")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("expected one session cookie")
	}
	cookie := cookies[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != prefix || cookie.Domain != "" || cookie.MaxAge != 900 || cookie.Value == code {
		t.Fatal("invalid cookie")
	}
	var body map[string]string
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || body["csrf"] == "" || strings.Contains(w.Body.String(), cookie.Value) {
		t.Fatal("invalid response")
	}
	if w := call(h, claim(form)); w.Code != 401 {
		t.Fatal("accepted replay")
	}
	r := local("GET", prefix+"status", "")
	if w := call(h, r); strings.Contains(w.Body.String(), body["csrf"]) {
		t.Fatal("csrf disclosed")
	}
	r.AddCookie(cookie)
	if w := call(h, r); !strings.Contains(w.Body.String(), body["csrf"]) {
		t.Fatal("cannot resume")
	}
	protected := c.protected(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, item := range []struct {
		cookie bool
		csrf   string
		want   int
	}{
		{false, "", 403}, {false, body["csrf"], 403}, {true, "", 403}, {true, rand.Text(), 403}, {true, body["csrf"], 204},
	} {
		r := local("POST", prefix+"checks", "")
		if item.cookie {
			r.AddCookie(cookie)
		}
		r.Header.Set("X-CSRF-Token", item.csrf)
		if w := call(protected, r); w.Code != item.want {
			t.Fatal("wrong protection decision")
		}
	}
}

func TestProtectedChecksCannotChooseTarget(t *testing.T) {
	c := config(t)
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	session, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	handler := New(c)
	for _, item := range []struct {
		body     string
		token    string
		expected int
	}{
		{"", "", 403}, {"", rand.Text(), 403}, {"host=example.invalid", csrf, 400}, {"", csrf, 200},
	} {
		r := local("POST", prefix+"checks", item.body)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: session})
		r.Header.Set("X-CSRF-Token", item.token)
		w := call(handler, r)
		if w.Code != item.expected {
			t.Errorf("unexpected response: %d", w.Code)
		}
		if w.Code == 200 && !strings.Contains(w.Body.String(), `"status":"block"`) {
			t.Fatal("missing database block")
		}
	}
}

func TestInstallBoundaries(t *testing.T) {
	c := config(t)
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	h := New(c)
	for _, endpoint := range []string{"database", "domain", "admin-path", "site", "submit"} {
		r := local("POST", prefix+endpoint, "{}")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		if w := call(h, r); w.Code != 403 {
			t.Fatal("accepted without CSRF")
		}
		r.Header.Set("X-CSRF-Token", csrf)
		if w := call(h, r); w.Code < 400 {
			t.Fatal("accepted without draft")
		}
		r = local("POST", prefix+endpoint, `{"unexpected":true}`)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		r.Header.Set("X-CSRF-Token", csrf)
		if w := call(h, r); w.Code != 400 {
			t.Fatal("accepted extra fields")
		}
	}
	if w := call(h, local("POST", prefix+"recover", "")); w.Code != 404 {
		t.Fatal("public recovery")
	}
}

const publicOrigin = "http://203.0.113.10:8080"

func remoteInstallRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, publicOrigin+path, strings.NewReader(body))
	r.RemoteAddr = "198.51.100.12:55123"
	if method == "POST" {
		r.Header.Set("Origin", publicOrigin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return r
}

func TestRemoteHTTPWizardScope(t *testing.T) {
	c := config(t)
	h := New(c)
	if _, err := c.Gate.Store.Init(time.Now()); err != nil {
		t.Fatal(err)
	}
	paths := []string{"/install", "/install/", "/mark.svg", "/mode.js", prefix + "status"}
	indexHTML, err := fs.ReadFile(web.Dist(), "index.html")
	if err != nil {
		t.Fatal(err)
	}
	portalAssets := extractIndexAssets(web.Dist(), indexHTML)
	assets, err := fs.ReadDir(web.Dist(), "assets")
	if err != nil {
		t.Fatal(err)
	}
	var adminOnlyAssets []string
	for _, asset := range assets {
		webPath := "/assets/" + asset.Name()
		if portalAssets[webPath] {
			paths = append(paths, webPath)
		} else {
			adminOnlyAssets = append(adminOnlyAssets, webPath)
		}
	}
	for _, path := range paths {
		if w := call(h, remoteInstallRequest("GET", path, "")); w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
	for _, path := range adminOnlyAssets {
		if w := call(h, remoteInstallRequest("GET", path, "")); w.Code != 403 {
			t.Errorf("admin asset GET %s during remote install: got %d, want 403", path, w.Code)
		}
	}
	ipv6 := remoteInstallRequest("GET", "/install", "")
	ipv6.Host = "[2001:db8::1]:8080"
	ipv6.Header.Set("Origin", "http://"+ipv6.Host)
	if w := call(h, ipv6); w.Code != 200 {
		t.Errorf("IPv6 wizard: %d", w.Code)
	}
	for _, path := range []string{"/", "/login", "/admin", authPrefix + "session", "/api/v1/me", prefix + "recover",
		prefix + "claim", prefix + "status/", "/assets/", "/assets/index-missing.js", "/assets/foo/bar.js"} {
		if w := call(h, remoteInstallRequest("GET", path, "")); w.Code != 403 {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/install?code=ignored", "/install//", "/%69nstall", "/assets/../install",
		"/assets/%2e%2e/install", "/assets/a%2fb.js", prefix + "status?x", prefix + "status/."} {
		if w := call(h, remoteInstallRequest("GET", path, "")); w.Code != 400 {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/install", "/mode.js", prefix + "status", prefix + "recover", authPrefix + "login"} {
		if w := call(h, remoteInstallRequest("POST", path, "")); w.Code != 403 || !strings.Contains(w.Body.String(), "untrusted_origin") {
			t.Errorf("allowed POST %s", path)
		}
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "example.invalid:8080" },
		func(r *http.Request) { r.Host = "127.0.0.1:8080" },
		func(r *http.Request) { r.Host = "203.0.113.10:80" },
		func(r *http.Request) { r.Host = "203.0.113.10" },
		func(r *http.Request) { r.Host = "203.0.113.10.:8080" },
		func(r *http.Request) { r.Header.Set("Forwarded", "proto=https") },
		func(r *http.Request) { r.Header.Set("X-Forwarded-Host", r.Host) },
		func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		func(r *http.Request) { r.Header.Set("Origin", "https://example.invalid") },
	} {
		r := remoteInstallRequest("GET", prefix+"status", "")
		change(r)
		if call(h, r).Code != 403 {
			t.Error("untrusted status request accepted")
		}
	}
	proxied := c
	proxied.Access, err = ParseAccess("https://panel.example.invalid", "127.0.0.1")
	if err != nil || call(New(proxied), remoteInstallRequest("GET", "/install", "")).Code != 403 {
		t.Fatal("bypassed trusted proxy")
	}
	// Partial installation evidence must close the exception even on a warm server.
	if err := os.WriteFile(filepath.Join(c.Gate.Store.Data, "state", "install.pending"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if w := call(h, remoteInstallRequest("GET", path, "")); w.Code != 403 {
			t.Errorf("GET %s still accessible: %d", path, w.Code)
		}
	}
}

func TestRemoteHTTPWizardClaim(t *testing.T) {
	t.Run("wrong codes trigger backoff", func(t *testing.T) {
		h, claim, _ := remoteClaim(t)
		for _, want := range []int{401, 401, 401, 429} {
			if w := call(h, claim(rand.Text())); w.Code != want {
				t.Fatalf("wrong code: got %d, want %d", w.Code, want)
			}
		}
	})
	h, claim, code := remoteClaim(t)
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Origin", origin) },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Set("Origin", "http://203.0.113.10:8081") },
		func(r *http.Request) { r.Header.Add("Origin", publicOrigin) },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Del("Cookie") },
		func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
	} {
		r := claim(code)
		change(r)
		if w := call(h, r); w.Code != 403 {
			t.Fatalf("untrusted claim: %d", w.Code)
		}
	}
	w := call(h, claim(code))
	var state map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state["csrf"] == "" {
		t.Fatal("claim failed")
	}
	cookie := w.Result().Cookies()[0]
	if cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != prefix {
		t.Fatal("invalid remote installation cookie")
	}
	if call(h, claim(code)).Code != 401 {
		t.Fatal("accepted replay")
	}
	for _, endpoint := range []string{"checks", "database", "domain", "admin-path", "site", "submit"} {
		r := remoteInstallRequest("POST", prefix+endpoint, "")
		r.AddCookie(cookie)
		if w := call(h, r); w.Code != 403 || !strings.Contains(w.Body.String(), "session_required") {
			t.Errorf("%s: missing CSRF not rejected by session gate", endpoint)
		}
		r.Header.Set("X-CSRF-Token", state["csrf"])
		want := 400 // missing JSON payload
		if endpoint == "checks" {
			want = 200
		}
		if w := call(h, r); w.Code != want {
			t.Errorf("%s: got %d, want %d", endpoint, w.Code, want)
		}
	}
}

func remoteClaim(t *testing.T) (http.Handler, func(string) *http.Request, string) {
	t.Helper()
	c := config(t)
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h := New(c)
	ready := call(h, remoteInstallRequest("GET", prefix+"status", ""))
	var state map[string]string
	if json.Unmarshal(ready.Body.Bytes(), &state) != nil || state["claimCsrf"] == "" {
		t.Fatal("missing claim CSRF")
	}
	claim := func(value string) *http.Request {
		r := remoteInstallRequest("POST", prefix+"claim", url.Values{"code": {value}}.Encode())
		r.AddCookie(ready.Result().Cookies()[0])
		r.Header.Set("X-CSRF-Token", state["claimCsrf"])
		return r
	}
	return h, claim, code
}

func TestAutoTLSWizardBeforeFirstCertificate(t *testing.T) {
	c := config(t)
	access, err := ParseAccessWithMode("https://panel.example.test", "", true)
	if err != nil {
		t.Fatal(err)
	}
	c.Access = access
	if _, err = c.Gate.Store.Init(time.Now()); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "http://203.0.113.10"+prefix+"status", nil)
	r.RemoteAddr = "198.51.100.10:5555"
	w := call(New(c), r)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].Secure {
		t.Fatal("cannot claim from the direct HTTP wizard before ACME")
	}
	if !access.isSecureCookieRequest(r) {
		t.Fatal("weakened secure cookies outside wizard")
	}
}
