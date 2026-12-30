package httpapi

import (
	"crypto/rand"
	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestThrottle(t *testing.T) {
	a := auth{}
	for range 8 {
		if !a.allow("127.0.0.1:1", "User@example.invalid") {
			t.Fatal("early lockout")
		}
	}
	if a.allow("127.0.0.2:2", " user@example.invalid ") {
		t.Fatal("account limit bypass")
	}
	for range 16 {
		a.allow("127.0.0.1:2", rand.Text())
	}
	if a.allow("127.0.0.1:3", rand.Text()) {
		t.Fatal("peer limit bypass")
	}
}
func TestLiveInstallAndLogin(t *testing.T) {
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	file := func(value string) string {
		path := filepath.Join(t.TempDir(), "private")
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	c := config(t)
	c.Domains = acmetest.NewInstallManager(t)
	c.Database = install.Database{Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: file(pg.MigrationPassword), RuntimePasswordFile: file(pg.RuntimePassword)}
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: cookieName, Value: token}
	h := New(c)
	post := func(path string, body any, want int) *httptest.ResponseRecorder {
		raw := ""
		if body != nil {
			data, _ := json.Marshal(body)
			raw = string(data)
		}
		r := local("POST", path, raw)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(cookie)
		w := call(h, r)
		if w.Code != want {
			t.Fatalf("%s expected %d, got %d", path, want, w.Code)
		}
		return w
	}
	field := func(w *httptest.ResponseRecorder, key string) string {
		var obj map[string]any
		if json.Unmarshal(w.Body.Bytes(), &obj) != nil || obj[key] == nil {
			t.Fatal("missing", key)
		}
		return obj[key].(string)
	}
	db := post(prefix+"database", map[string]string{"kind": "bundled"}, 200)
	password := rand.Text() + "!1Az"
	email := "Admin@example.invalid"
	post(prefix+"domain", map[string]string{"databaseId": field(db, "databaseId"), "domain": acmetest.Host}, 200)
	site := post(prefix+"site", map[string]string{"databaseId": field(db, "databaseId"), "domain": acmetest.Host, "name": "DS", "email": email, "password": password, "confirm": password,
		"mode": "production", "currency": "CNY", "timezone": "UTC", "origin": origin}, 200)
	for _, secret := range []string{email, password, pg.Migration, pg.Runtime, pg.RuntimePassword, pg.MigrationPassword} {
		if strings.Contains(db.Body.String()+site.Body.String(), secret) {
			t.Fatal("secret disclosed")
		}
	}
	submit := map[string]string{"requestId": field(site, "requestId")}
	w := post(prefix+"submit", submit, 201)
	if w.Result().Cookies()[0].MaxAge != -1 {
		t.Fatal("install cookie survived")
	}
	post(prefix+"submit", submit, 409)
	for _, path := range []string{"/install", "/login", "/mode.js", prefix + "status", authPrefix + "session"} {
		if w := call(h, remoteInstallRequest("GET", path, "")); w.Code != 403 {
			t.Errorf("remote GET %s after installation: %d", path, w.Code)
		}
	}
	if call(h, remoteInstallRequest("POST", prefix+"submit", "")).Code != 403 {
		t.Fatal("remote submit still accessible")
	}
	c.Database = install.Database{}
	h = New(c) // restarted, without any migration configuration
	for _, path := range []string{"/install", "/install/", prefix + "status", prefix + "checks", prefix + "claim", prefix + "database", prefix + "domain", prefix + "site"} {
		if call(h, local("GET", path, "")).Code != 404 {
			t.Fatal("open install route")
		}
	}
	if call(h, local("GET", "/home", "")).Header().Get("Location") != "/login" {
		t.Fatal("anonymous home")
	}
	w = call(h, local("GET", authPrefix+"session", ""))
	cookie = w.Result().Cookies()[0]
	old := cookie.Value
	credentials := map[string]string{"email": email, "password": password}
	post(authPrefix+"login", credentials, 403)
	csrf = field(w, "csrf")
	r := local("POST", authPrefix+"login", "")
	r.Header.Set("Origin", "https://example.invalid")
	r.Header.Set("X-CSRF-Token", csrf)
	r.AddCookie(cookie)
	if call(h, r).Code != 403 {
		t.Fatal("untrusted origin")
	}
	wrong := post(authPrefix+"login", map[string]string{"email": email, "password": rand.Text()}, 401)
	missing := post(authPrefix+"login", map[string]string{"email": "none@example.invalid", "password": password}, 401)
	if wrong.Body.String() != missing.Body.String() {
		t.Fatal("enumeration")
	}
	w = post(authPrefix+"login", credentials, 200)
	cookie = w.Result().Cookies()[0]
	if cookie.Value == old || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Fatal("invalid session")
	}
	getHome := func() int {
		r := local("GET", "/home", "")
		r.AddCookie(cookie)
		return call(h, r).Code
	}
	if getHome() != 200 {
		t.Fatal("session unavailable")
	}
	post(authPrefix+"logout", nil, 403)
	csrf = field(w, "csrf")
	post(authPrefix+"theme", map[string]string{"theme": "unknown"}, 403)
	for _, test := range []struct {
		stmt     string
		expected int
	}{
		{"UPDATE ds_panel.sessions SET last_seen_at=now()-interval '31 minutes'", 303},
		{"UPDATE ds_panel.sessions SET last_seen_at=now(),expires_at=now()-interval '1 minute'", 303},
		{"UPDATE ds_panel.sessions SET expires_at=now()+interval '1 hour'", 200},
		{"UPDATE ds_panel.users SET auth_version=2", 303},
		{"UPDATE ds_panel.users SET auth_version=1", 200},
	} {
		if _, err := pg.DB.Exec(test.stmt); err != nil || getHome() != test.expected {
			t.Fatal("session validity", err)
		}
	}
	post(authPrefix+"logout", nil, 204)
	post(authPrefix+"theme", map[string]string{"theme": "dark"}, 401)
	if getHome() != 303 {
		t.Fatal("revoked session reused")
	}
	if _, err := pg.DB.Exec("DELETE FROM ds_panel.installation"); err != nil {
		t.Fatal(err)
	}
	if w := call(h, local("GET", "/login", "")); w.Code != 503 || !strings.Contains(w.Body.String(), "DS-I301") {
		t.Fatal("missing maintenance")
	}
}
