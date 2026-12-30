package httpapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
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
)

type data = map[string]any
type browser struct {
	t                         *testing.T
	h                         http.Handler
	cookie                    *http.Cookie
	csrf, email, password, id string
}

func (b *browser) send(method, path string, in data) *httptest.ResponseRecorder {
	raw := ""
	if in != nil {
		v, _ := json.Marshal(in)
		raw = string(v)
	}
	r := local(method, "/api/v1/"+path, raw)
	r.Header.Set("Content-Type", "application/json")
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	r.Header.Set("X-CSRF-Token", b.csrf)
	return call(b.h, r)
}
func (b *browser) do(path string, in data, want int) data {
	b.t.Helper()
	method := "GET"
	if in != nil {
		method = "POST"
	}
	w := b.send(method, path, in)
	if w.Code != want {
		b.t.Fatalf("%s expected %d, got %d", path, want, w.Code)
	}
	var obj data
	if w.Code != 204 && json.Unmarshal(w.Body.Bytes(), &obj) != nil {
		b.t.Fatal("bad response")
	}
	if cookies := w.Result().Cookies(); len(cookies) > 0 {
		b.cookie = cookies[0]
	}
	if csrf, ok := obj["csrf"].(string); ok {
		b.csrf = csrf
	}
	return obj
}
func (b *browser) login() {
	b.t.Helper()
	b.do("auth/session", nil, 200)
	b.do("auth/login", data{"email": b.email, "password": b.password}, 200)
	b.id = b.do("me", nil, 200)["account"].(data)["id"].(string)
}
func (b *browser) fresh() {
	b.t.Helper()
	old := b.cookie.Value
	b.do("auth/reauth", data{"password": b.password}, 200)
	if old == b.cookie.Value {
		b.t.Fatal("no rotation")
	}
}
func (b *browser) another() *browser {
	return &browser{t: b.t, h: b.h, email: b.email, password: b.password}
}
func (b *browser) member(name string) *browser {
	b.t.Helper()
	user := &browser{t: b.t, h: b.h, email: name + "@example.invalid", password: rand.Text() + "!q7A"}
	user.do("auth/session", nil, 200)
	body := data{"email": user.email, "password": user.password, "confirm": user.password}
	user.do("auth/register", body, 202)
	user.login()
	return user
}

func installed(t *testing.T) (*browser, *sql.DB) { return installedMode(t, "demo") }
func installedMode(t *testing.T, mode string) (*browser, *sql.DB) {
	return configuredSite(t, mode, false)
}
func configuredSite(t *testing.T, mode string, demoTopUp bool) (*browser, *sql.DB) {
	b, db, _ := configuredSiteWithVault(t, mode, demoTopUp)
	return b, db
}

func configuredSiteWithVault(t *testing.T, mode string, demoTopUp bool) (*browser, *sql.DB, install.Vault) {
	t.Helper()
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	private := func(value string) string {
		path := filepath.Join(t.TempDir(), "credential")
		if os.WriteFile(path, []byte(value), 0600) != nil {
			t.Fatal("fixture")
		}
		return path
	}
	c := config(t)
	c.DemoTopUp = demoTopUp
	c.Database = install.Database{Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: private(pg.MigrationPassword), RuntimePasswordFile: private(pg.RuntimePassword)}
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	f := install.Flow{Gate: c.Gate, Bundled: c.Database, Origin: origin}
	ref, err := f.CheckDatabase(t.Context(), s, csrf, install.DatabaseInput{Kind: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, email: "owner@example.invalid", password: rand.Text() + "#a8B"}
	f.Domains = acmetest.NewInstallManager(t)
	if _, err := f.BindDomain(t.Context(), s, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	review, err := f.Prepare(t.Context(), s, csrf, ref, install.SiteInput{Settings: install.Settings{Domain: acmetest.Host, Name: "test", Mode: mode, Currency: "CNY", Origin: origin, Timezone: "UTC"}, Email: b.email, Password: b.password, Confirm: b.password})
	if err != nil || f.Submit(t.Context(), s, csrf, review.RequestID) != nil {
		t.Fatal("fixture install")
	}
	b.h = New(c)
	b.login()
	b.do("admin/registration", data{"enabled": true}, 403)
	b.fresh()
	b.do("admin/registration", data{"enabled": true}, 200)
	dep := &install.Deployment{Store: c.Gate.Store, Origin: origin}
	t.Cleanup(dep.Close)
	run, err := dep.Current(t.Context())
	if err != nil || run == nil {
		t.Fatalf("fixture runtime vault: %v", err)
	}
	return b, pg.DB, run.Vault
}

func TestIdentityBoundaries(t *testing.T) {
	owner, db := installed(t)
	a, b := owner.member("alice"), owner.member("bob")
	a.do("me/profile", data{"name": "Alice"}, 200)
	b.do("me/profile", data{"name": "Bob"}, 200)
	a.do("me/profile", data{"id": b.id, "name": "Alice"}, 403)
	a.do("me/password", data{"id": b.id}, 403)
	for _, path := range []string{"me", "me/sessions", "me/activity"} {
		a.do(path+"?id="+b.id, nil, 403)
		raw, _ := json.Marshal(a.do(path, nil, 200))
		if strings.Contains(string(raw), b.id) || strings.Contains(string(raw), b.email) {
			t.Fatal("identity leak")
		}
	}
	sessionID := b.do("me/sessions", nil, 200)["sessions"].([]any)[0].(data)["id"]
	a.do("me/sessions/revoke", data{"id": sessionID}, 403)
	b.do("me", nil, 200)
	a.do("admin/users", nil, 403)
	a.do("admin/audit", nil, 403)
	a.do("admin/users/status", data{"id": b.id, "enabled": false}, 403)
	r := local("GET", "/admin", "")
	r.AddCookie(a.cookie)
	if call(a.h, r).Code != 403 {
		t.Fatal("admin UI open")
	}
	owner.do("admin/users/status", data{"id": owner.id, "enabled": false}, 409)
	owner.do("admin/users/roles", data{"id": owner.id, "roles": []string{"admin"}}, 409)
	owner.do("admin/users?sort=invalid", nil, 422)
	matches := owner.do("admin/users?q=alice&sort=email&direction=asc", nil, 200)["users"].([]any)
	if len(matches) != 1 {
		t.Fatal("search failed")
	}
	owner.do("admin/users/roles", data{"id": a.id, "roles": []string{"support"}}, 200)
	a.do("me", nil, 401)
	support := a.another()
	support.login()
	support.fresh()
	adjust := data{"id": b.id, "reason": "reconciliation"}
	support.do("admin/ledger/adjust-check", adjust, 403)
	support.do("admin/users/roles", data{"id": b.id, "roles": []string{"admin"}}, 403)
	support.do("admin/users", nil, 403)
	logs := owner.do("admin/audit?action=admin.adjust_check&outcome=denied", nil, 200)["events"].([]any)
	if len(logs) != 1 || logs[0].(data)["actor"] != a.id || logs[0].(data)["target"] != b.id {
		t.Fatal("missing denied audit")
	}
	requestID := logs[0].(data)["requestId"].(string)
	matched := owner.do("admin/audit?target="+b.id+"&request_id="+requestID, nil, 200)["events"].([]any)
	if len(matched) != 1 {
		t.Fatal("audit filters")
	}
	owner.do("admin/ledger/adjust-check", adjust, 200)
	owner.do("admin/users/roles", data{"id": a.id, "roles": []string{"finance"}}, 200)
	finance := a.another()
	finance.login()
	finance.do("admin/ledger/adjust-check", adjust, 403)
	finance.fresh()
	finance.do("admin/ledger/adjust-check", adjust, 200)
	finance.do("admin/users/status", data{"id": b.id, "enabled": false}, 403)
	owner.do("admin/users/status", data{"id": b.id, "enabled": false}, 200)
	b.do("me", nil, 401)
	b.do("me/profile", data{"name": "x"}, 401)
	var valid bool
	if db.QueryRow(`SELECT auth_version>1 AND NOT EXISTS(SELECT FROM ds_panel.sessions WHERE user_id=u.id AND revoked_at IS NULL) FROM ds_panel.users u WHERE id=$1`, b.id).Scan(&valid) != nil || !valid {
		t.Fatal("sessions still valid")
	}
	if _, err := db.Exec("DELETE FROM ds_panel.audit_logs"); err == nil {
		t.Fatal("audit deletion allowed")
	}
	owner.do("admin/users/status", data{"id": b.id, "enabled": true}, 200)
	b.do("me", nil, 401)
}

func TestNewPasswordRules(t *testing.T) {
	owner, _ := installed(t)
	user := owner.another()
	user.email = "short@example.invalid"
	user.do("auth/session", nil, 200)
	for _, path := range []string{"auth/register", "auth/recover"} {
		body := data{"email": user.email, "password": "Aaaaaa1", "confirm": "Aaaaaa1"}
		if got := user.do(path, body, 422)["error"]; got != "password_symbol" {
			t.Fatalf("%s: got %v", path, got)
		}
	}
	user.password = "Aaaaaa!"
	user.do("auth/register", data{"email": user.email, "password": user.password, "confirm": user.password}, 202)
	user.login()
	body := data{"current": user.password, "password": "aaaaaa!", "confirm": "aaaaaa!"}
	if got := user.do("me/password", body, 422)["error"]; got != "password_upper" {
		t.Fatalf("me/password: got %v", got)
	}
}

func TestRecoveryAndCSRF(t *testing.T) {
	owner, db := installed(t)
	user := owner.member("member")
	var before, after string
	snapshot := func(out *string) {
		if db.QueryRow(`SELECT row_to_json(u)::text || (SELECT json_agg(s ORDER BY s.id)::text FROM ds_panel.sessions s) ||
 (SELECT count(*)::text FROM ds_panel.audit_logs) FROM ds_panel.users u WHERE id=$1`, user.id).Scan(out) != nil {
			t.Fatal("snapshot failed")
		}
	}
	snapshot(&before)
	forged := *owner
	forged.csrf = user.csrf
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		if forged.send(method, "admin/users/status", data{"id": user.id, "enabled": false}).Code != 403 {
			t.Fatal("CSRF accepted")
		}
	}
	snapshot(&after)
	if before != after {
		t.Fatal("CSRF changed data")
	}
	extra := user.another()
	extra.login()
	user.do("me/sessions/revoke", data{"others": true}, 200)
	extra.do("me", nil, 401)
	extra = user.another()
	extra.login()
	previous := *user
	next := rand.Text() + "!a8Z"
	user.do("me/password", data{"current": user.password, "password": next, "confirm": next}, 200)
	user.password = next
	previous.do("me", nil, 401)
	extra.do("me", nil, 401)
	user.do("me", nil, 200)
	grant := owner.do("admin/users/recover", data{"id": user.id, "reason": "identity_verified"}, 200)["recoveryToken"].(string)
	reset := user.another()
	reset.do("auth/session", nil, 200)
	password := rand.Text() + "!1aZ"
	body := data{"email": user.email, "code": grant, "password": password, "confirm": password}
	reset.do("auth/recover", body, 200)
	user.do("me", nil, 401)
	again := user.another()
	again.do("auth/session", nil, 200)
	again.do("auth/recover", body, 401)
	again.password = password
	again.login()
	owner.do("admin/registration", data{"enabled": false}, 200)
	again.do("auth/register", data{"email": again.email, "password": password, "confirm": password}, 403)
	var log string
	if db.QueryRow("SELECT json_agg(a)::text FROM ds_panel.audit_logs a").Scan(&log) != nil {
		t.Fatal("read audit")
	}
	for _, v := range []string{next, password, grant, user.csrf, user.cookie.Value} {
		if strings.Contains(log, v) {
			t.Fatal("security material in audit")
		}
	}
}

func dynamic(secret string, step int64) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	m := hmac.New(sha1.New, key)
	m.Write(binary.BigEndian.AppendUint64(nil, uint64(step)))
	sum := m.Sum(nil)
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[sum[19]&15:])&0x7fffffff)%1000000)
}

func TestFactors(t *testing.T) {
	owner, db := installed(t)
	user := owner.member("factor")
	user.fresh()
	setup := user.do("me/mfa/enroll", data{}, 200)
	secret := setup["secret"].(string)
	if !strings.HasPrefix(setup["uri"].(string), "otpauth://totp/") {
		t.Fatal("not TOTP")
	}
	step := time.Now().Unix() / 30
	code := dynamic(secret, step)
	user.do("me/mfa/activate", data{"code": "invalid"}, 401)
	codes := user.do("me/mfa/activate", data{"code": code}, 200)["codes"].([]any)
	if len(codes) != 10 {
		t.Fatal("missing codes")
	}
	challenge := func() *browser {
		b := user.another()
		b.do("auth/session", nil, 200)
		b.do("auth/login", data{"email": b.email, "password": b.password}, 202)
		b.do("me", nil, 401)
		return b
	}
	second := challenge()
	second.do("auth/challenge", data{"code": code}, 401)
	second.do("auth/challenge", data{"code": dynamic(secret, step+1)}, 200)
	second.do("me", nil, 200)
	third := challenge()
	third.do("auth/challenge", data{"code": codes[0]}, 200)
	fourth := challenge()
	fourth.do("auth/challenge", data{"code": codes[0]}, 401)
	third.do("auth/reauth", data{"password": third.password, "code": codes[1]}, 200)
	third.do("me/mfa/regenerate", data{}, 200)
	second.do("me", nil, 401)
	fourth.do("auth/challenge", data{"code": codes[2]}, 401)
	var sealed []byte
	var logs string
	if db.QueryRow("SELECT mfa_secret,(SELECT json_agg(a)::text FROM ds_panel.audit_logs a) FROM ds_panel.users WHERE id=$1", user.id).Scan(&sealed, &logs) != nil {
		t.Fatal("seed missing")
	}
	for _, s := range []string{secret, codes[0].(string), user.cookie.Value} {
		if strings.Contains(string(sealed)+logs, s) {
			t.Fatal("secret persisted")
		}
	}
	owner.do("admin/users/reset-mfa", data{"id": user.id, "reason": "lost_access"}, 200)
	third.do("me", nil, 401)
	final := user.another()
	final.login()
	final.fresh()
	setup = final.do("me/mfa/enroll", data{}, 200)
	next := dynamic(setup["secret"].(string), time.Now().Unix()/30)
	backup := final.do("me/mfa/activate", data{"code": next}, 200)["codes"].([]any)
	final.do("me/mfa/disable", data{}, 403)
	final.do("auth/reauth", data{"password": final.password, "code": backup[0]}, 200)
	old := *final
	final.do("me/mfa/disable", data{}, 200)
	old.do("me", nil, 401)
	if final.do("me", nil, 200)["account"].(data)["mfa"] != false {
		t.Fatal("MFA still enabled")
	}
}

func TestAdministrativeHierarchy(t *testing.T) {
	owner, db := installed(t)
	member := owner.member("staff")
	other := owner.member("operations")
	assign := func(id, role string) { owner.do("admin/users/roles", data{"id": id, "roles": []string{role}}, 200) }
	assign(member.id, "admin")
	assign(other.id, "operations")
	admin, ops := member.another(), other.another()
	admin.login()
	admin.fresh()
	ops.login()
	ops.do("admin/users", nil, 403)
	ops.do("admin/audit", nil, 403)
	ops.do("admin/ledger/adjust-check", data{"id": admin.id, "reason": "duplicate"}, 403)
	admin.do("admin/users?id="+ops.id, nil, 200)
	admin.do("admin/users/roles", data{"id": ops.id, "roles": []string{"owner"}}, 403)
	admin.do("admin/users/roles", data{"id": admin.id, "roles": []string{"finance"}}, 403)
	admin.do("admin/users/recover", data{"id": owner.id, "reason": "lost_access"}, 403)
	admin.do("admin/ledger/adjust-check", data{"id": ops.id, "reason": "duplicate"}, 403)
	admin.do("admin/users/revoke", data{"id": ops.id}, 200)
	ops.do("me", nil, 401)
	if _, err := db.Exec("UPDATE ds_panel.sessions SET reauthenticated_at=now()-interval '6 minutes' WHERE user_id=$1", admin.id); err != nil {
		t.Fatal("expire recent verification")
	}
	admin.do("admin/registration", data{"enabled": false}, 403)
	assign(member.id, "owner")
	second := member.another()
	second.login()
	second.fresh()
	// Racing two self-removals must not leave the site without an active owner.
	results := make(chan int, 2)
	for _, b := range []*browser{owner, second} {
		go func() {
			results <- b.send("POST", "admin/users/roles", data{"id": b.id, "roles": []string{"user"}}).Code
		}()
	}
	first, last := <-results, <-results
	if !(first == 200 && last == 409 || last == 200 && first == 409) {
		t.Fatalf("expected one successful change, got %d, %d", first, last)
	}
	var count int
	if db.QueryRow(`SELECT count(*) FROM ds_panel.user_roles ur JOIN ds_panel.roles r ON r.id=ur.role_id
 JOIN ds_panel.users u ON u.id=ur.user_id WHERE r.code='owner' AND u.status='active'`).Scan(&count) != nil || count != 1 {
		t.Fatal("lost owner")
	}
}

func TestExpiredRecoveryAndRateLimits(t *testing.T) {
	owner, db := installed(t)
	member := owner.member("member")
	anon := member.another()
	anon.do("auth/session", nil, 200)
	registration := data{"email": member.email, "password": member.password, "confirm": member.password}
	duplicate := anon.do("auth/register", registration, 202)
	if len(duplicate) != 0 {
		t.Fatal("registration disclosed state")
	}
	grant := owner.do("admin/users/recover", data{"id": member.id, "reason": "security_incident"}, 200)["recoveryToken"]
	if _, err := db.Exec("UPDATE ds_panel.password_recoveries SET expires_at=now()"); err != nil {
		t.Fatal("expire recovery")
	}
	registration["code"] = grant
	anon.do("auth/recover", registration, 401)
	member.do("me", nil, 200)
	for range 7 {
		anon.do("auth/recover", registration, 401)
	}
	anon.do("auth/recover", registration, 429)
	member.do("me", nil, 200)
}
