package httpapi

import (
	"crypto/rand"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
	"ds-panel/web"
)

func TestCustomAdminPathSeparationAndUpdate(t *testing.T) {
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	writeSecret := func(val string) string {
		p := filepath.Join(t.TempDir(), "cred")
		if err := os.WriteFile(p, []byte(val), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	c := config(t)
	c.DefaultAdminPath = "/xyz-manage"
	c.Domains = acmetest.NewInstallManager(t)
	c.Database = install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: writeSecret(pg.MigrationPassword), RuntimePasswordFile: writeSecret(pg.RuntimePassword),
	}
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	installCookie := &http.Cookie{Name: cookieName, Value: token}
	h := New(c)

	postInstall := func(path string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw := ""
		if body != nil {
			data, _ := json.Marshal(body)
			raw = string(data)
		}
		r := local("POST", path, raw)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(installCookie)
		w := call(h, r)
		if w.Code != want {
			t.Fatalf("%s expected %d, got %d (%s)", path, want, w.Code, w.Body.String())
		}
		return w
	}

	// Checks returns prefilled defaultAdminPath.
	chkW := postInstall(prefix+"checks", nil, 200)
	var chkObj map[string]any
	if err := json.Unmarshal(chkW.Body.Bytes(), &chkObj); err != nil || chkObj["defaultAdminPath"] != "/xyz-manage" {
		t.Fatalf("checks defaultAdminPath = %v", chkObj["defaultAdminPath"])
	}

	dbW := postInstall(prefix+"database", map[string]string{"kind": "bundled"}, 200)
	var dbObj map[string]string
	_ = json.Unmarshal(dbW.Body.Bytes(), &dbObj)
	dbID := dbObj["databaseId"]

	postInstall(prefix+"domain", map[string]string{"databaseId": dbID, "domain": acmetest.Host}, 200)

	// Install wizard admin-path validation.
	for _, bad := range []string{"", "admin", "/a", "/a/b", "/login", "/api", "/home", "/assets", "/mark.svg"} {
		postInstall(prefix+"admin-path", map[string]string{"databaseId": dbID, "adminPath": bad}, 422)
	}
	postInstall(prefix+"admin-path", map[string]string{"databaseId": dbID, "adminPath": "/xyz-manage"}, 200)

	password := rand.Text() + "!1Az"
	email := "owner@example.invalid"
	siteW := postInstall(prefix+"site", map[string]string{
		"databaseId": dbID, "domain": acmetest.Host, "adminPath": "/xyz-manage",
		"name": "DS", "email": email, "password": password, "confirm": password,
		"mode": "demo", "currency": "CNY", "timezone": "UTC", "origin": origin,
	}, 200)
	var siteObj map[string]any
	_ = json.Unmarshal(siteW.Body.Bytes(), &siteObj)
	reqID := siteObj["requestId"].(string)

	subW := postInstall(prefix+"submit", map[string]string{"requestId": reqID}, 201)
	var subObj map[string]string
	_ = json.Unmarshal(subW.Body.Bytes(), &subObj)
	if subObj["adminPath"] != "/xyz-manage" || !strings.HasSuffix(subObj["adminUrl"], "/xyz-manage") {
		t.Fatalf("unexpected submit response: %+v", subObj)
	}

	// 1. Old /admin and /admin/* must return 404 identical to any nonexistent path.
	notFoundW := call(h, local("GET", "/definitely-not-a-page", ""))
	if notFoundW.Code != 404 {
		t.Fatalf("nonexistent page expected 404, got %d", notFoundW.Code)
	}
	for _, p := range []string{"/admin", "/admin/overview", "/admin/products", "/admin/admin-path", "/admin/login"} {
		w := call(h, local("GET", p, ""))
		if w.Code != 404 || w.Body.String() != notFoundW.Body.String() {
			t.Fatalf("GET %s expected identical 404, got %d %q vs %q", p, w.Code, w.Body.String(), notFoundW.Body.String())
		}
	}

	// 2. Admin-only static assets must not be exposed on /assets/, only under /xyz-manage/assets/.
	portalIndex, _ := fs.ReadFile(web.Dist(), "index.html")
	portalAssets := extractIndexAssets(web.Dist(), portalIndex)
	entries, err := fs.ReadDir(web.Dist(), "assets")
	if err != nil {
		t.Fatal(err)
	}
	var adminAsset string
	for _, e := range entries {
		webPath := "/assets/" + e.Name()
		if !portalAssets[webPath] && strings.HasSuffix(e.Name(), ".js") {
			adminAsset = e.Name()
			break
		}
	}
	if adminAsset == "" {
		t.Fatal("expected dedicated admin JS bundle excluded from portalAssets")
	}
	if w := call(h, local("GET", "/assets/"+adminAsset, "")); w.Code != 404 {
		t.Fatalf("admin asset exposed at /assets/%s: %d", adminAsset, w.Code)
	}
	if w := call(h, local("GET", "/admin/assets/"+adminAsset, "")); w.Code != 404 {
		t.Fatalf("admin asset exposed at old /admin/assets/%s: %d", adminAsset, w.Code)
	}
	if w := call(h, local("GET", "/xyz-manage/assets/"+adminAsset, "")); w.Code != 200 || w.Body.Len() == 0 {
		t.Fatalf("admin asset missing at /xyz-manage/assets/%s: %d", adminAsset, w.Code)
	}

	// 3. Public/session endpoints never disclose adminPath.
	sessW := call(h, local("GET", authPrefix+"session", ""))
	if sessW.Code != 200 || strings.Contains(sessW.Body.String(), "xyz-manage") {
		t.Fatalf("anonymous session leaked adminPath: %s", sessW.Body.String())
	}
	anonCookie := sessW.Result().Cookies()[0]
	var sessObj map[string]any
	_ = json.Unmarshal(sessW.Body.Bytes(), &sessObj)
	anonCSRF := sessObj["csrf"].(string)

	// 4. Custom admin prefix serves admin.html when anonymous (for admin login), injecting data-admin-path.
	adminLoginW := call(h, local("GET", "/xyz-manage", ""))
	if adminLoginW.Code != 200 || !strings.Contains(adminLoginW.Body.String(), `data-admin-path="/xyz-manage"`) ||
		!strings.Contains(adminLoginW.Body.String(), `"/xyz-manage/assets/`) {
		t.Fatalf("GET /xyz-manage unexpected response: code=%d body=%s", adminLoginW.Code, adminLoginW.Body.String())
	}

	// Unauthenticated admin-path API rejected with 401.
	if w := call(h, local("GET", adminPathAPIEndpoint, "")); w.Code != 401 {
		t.Fatalf("unauthenticated GET admin-path API expected 401, got %d", w.Code)
	}

	// 5. Login as owner.
	loginReq := local("POST", authPrefix+"login", `{"email":"`+email+`","password":"`+password+`"}`)
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-CSRF-Token", anonCSRF)
	loginReq.AddCookie(anonCookie)
	loginW := call(h, loginReq)
	if loginW.Code != 200 {
		t.Fatalf("owner login failed: %d %s", loginW.Code, loginW.Body.String())
	}
	ownerCookie := loginW.Result().Cookies()[0]
	var loginObj map[string]any
	_ = json.Unmarshal(loginW.Body.Bytes(), &loginObj)
	ownerCSRF := loginObj["csrf"].(string)

	ownerCall := func(method, path, body string) *httptest.ResponseRecorder {
		r := local(method, path, body)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if method != "GET" {
			r.Header.Set("X-CSRF-Token", ownerCSRF)
		}
		r.AddCookie(ownerCookie)
		return call(h, r)
	}

	// Even authenticated session API does not expose adminPath.
	if w := ownerCall("GET", authPrefix+"session", ""); w.Code != 200 || strings.Contains(w.Body.String(), "xyz-manage") {
		t.Fatalf("authenticated session leaked adminPath: %s", w.Body.String())
	}

	// Owner can read admin pages and GET admin-path API.
	for _, p := range []string{"/xyz-manage", "/xyz-manage/overview", "/xyz-manage/admin-path"} {
		if w := ownerCall("GET", p, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `data-admin-path="/xyz-manage"`) {
			t.Fatalf("owner GET %s failed: %d", p, w.Code)
		}
	}
	if w := ownerCall("GET", adminPathAPIEndpoint, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"/xyz-manage"`) {
		t.Fatalf("owner GET admin-path API failed: %d %s", w.Code, w.Body.String())
	}

	// 6. PUT /api/v1/admin/admin-path requires reauth.
	if w := ownerCall("PUT", adminPathAPIEndpoint, `{"adminPath":"/ops-panel"}`); w.Code != 403 || !strings.Contains(w.Body.String(), "reauth_required") {
		t.Fatalf("PUT without reauth expected 403 reauth_required, got %d %s", w.Code, w.Body.String())
	}

	// Complete reauth.
	reauthW := ownerCall("POST", authPrefix+"reauth", `{"password":"`+password+`"}`)
	if reauthW.Code != 200 {
		t.Fatalf("reauth failed: %d %s", reauthW.Code, reauthW.Body.String())
	}
	if cookies := reauthW.Result().Cookies(); len(cookies) > 0 {
		ownerCookie = cookies[0]
	}
	var reauthObj map[string]any
	if json.Unmarshal(reauthW.Body.Bytes(), &reauthObj) == nil {
		if nextCSRF, ok := reauthObj["csrf"].(string); ok && nextCSRF != "" {
			ownerCSRF = nextCSRF
		}
	}

	// Reserved & invalid rejected with 422.
	if w := ownerCall("PUT", adminPathAPIEndpoint, `{"adminPath":"/login"}`); w.Code != 422 || !strings.Contains(w.Body.String(), "admin_path_reserved") {
		t.Fatalf("reserved path expected 422 admin_path_reserved, got %d %s", w.Code, w.Body.String())
	}
	if w := ownerCall("PUT", adminPathAPIEndpoint, `{"adminPath":"/x"}`); w.Code != 422 || !strings.Contains(w.Body.String(), "bad_admin_path") {
		t.Fatalf("short path expected 422 bad_admin_path, got %d %s", w.Code, w.Body.String())
	}

	// Update to /ops-panel succeeds and old /xyz-manage immediately returns 404.
	if w := ownerCall("PUT", adminPathAPIEndpoint, `{"adminPath":"/ops-panel"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"/ops-panel"`) {
		t.Fatalf("PUT /ops-panel failed: %d %s", w.Code, w.Body.String())
	}
	for _, old := range []string{"/xyz-manage", "/xyz-manage/overview", "/xyz-manage/assets/" + adminAsset} {
		if w := ownerCall("GET", old, ""); w.Code != 404 {
			t.Fatalf("old path %s still accessible after update: %d", old, w.Code)
		}
	}
	if w := ownerCall("GET", "/ops-panel/overview", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `data-admin-path="/ops-panel"`) {
		t.Fatalf("new path /ops-panel/overview failed: %d", w.Code)
	}

	// Resetting back to /admin is allowed.
	if w := ownerCall("PUT", adminPathAPIEndpoint, `{"adminPath":"/admin"}`); w.Code != 200 {
		t.Fatalf("PUT /admin failed: %d %s", w.Code, w.Body.String())
	}
	if w := ownerCall("GET", "/ops-panel", ""); w.Code != 404 {
		t.Fatalf("old /ops-panel expected 404, got %d", w.Code)
	}
	if w := ownerCall("GET", "/admin/overview", ""); w.Code != 200 {
		t.Fatalf("restored /admin/overview expected 200, got %d", w.Code)
	}
}
