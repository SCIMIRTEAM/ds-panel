package httpapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/domains"
	"ds-panel/internal/extensions"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/site"
	"ds-panel/internal/upgrade"
	"ds-panel/internal/upstream"
)

const authCookie = "__Host-ds_session"
const authPrefix = "/api/v1/auth/"

type auth struct {
	upstreamDB                   *sql.DB
	upstreams                    *upstream.Registry
	productionMarket, demoMarket *platform.OutboundProxy
	demoTopUp                    bool
	key                          []byte
	sandbox                      *extensions.Sandbox
	access                       Access
	domainMgr                    *domains.Manager
	upgradeMgr                   *upgrade.Manager
	mu                           sync.Mutex
	until                        time.Time
	attempts                     map[string]int
}

// Limit both principals and socket peers (a proxy shares the peer budget).
// Untrusted forwarding headers never create fresh rate-limit buckets.
func (a *auth) allow(remote, email string) bool {
	host, _, _ := net.SplitHostPort(remote)
	peer, account := "ip/"+host, "user/"+strings.ToLower(strings.TrimSpace(email))
	a.mu.Lock()
	defer a.mu.Unlock()
	if !time.Now().Before(a.until) {
		a.until = time.Now().Add(time.Minute)
		a.attempts = make(map[string]int)
	}
	if a.attempts[peer] >= 24 || a.attempts[account] >= 8 || len(a.attempts) >= 8192 {
		return false
	}
	a.attempts[peer]++
	a.attempts[account]++
	return true
}
func (a *auth) csrf(token string) string {
	mac := hmac.New(sha256.New, a.key)
	mac.Write([]byte(token))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func setAuth(w http.ResponseWriter, token string, age int) {
	http.SetCookie(w, &http.Cookie{Name: authCookie, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: age, Value: token})
}

var routes = map[string]string{
	"POST auth/login": "session.login", "POST auth/logout": "session.logout", "POST auth/theme": "account.theme",
	"POST auth/register": "account.register", "POST auth/recover": "recovery.complete",
	"POST auth/challenge": "mfa.verify", "POST auth/reauth": "session.reauth",
	"GET me": "account.read", "POST me/profile": "account.profile", "POST me/password": "account.password",
	"GET me/sessions": "sessions.read", "POST me/sessions/revoke": "session.revoke", "GET me/activity": "activity.read",
	"POST me/mfa/enroll": "mfa.enroll", "POST me/mfa/activate": "mfa.activate",
	"POST me/mfa/regenerate": "mfa.regenerate", "POST me/mfa/disable": "mfa.disable",
	"GET admin/users": "admin.users.read", "GET admin/audit": "admin.audit.read",
	"POST admin/registration": "admin.registration", "POST admin/users/status": "admin.status",
	"POST admin/users/roles": "admin.roles", "POST admin/users/revoke": "admin.revoke",
	"POST admin/users/recover": "admin.recover", "POST admin/users/reset-mfa": "admin.mfa_reset",
	"POST admin/ledger/adjust-check": "admin.adjust_check",
}

func filters(r *http.Request, in *identity.Input) bool {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false
	}
	for key, list := range values {
		if len(list) != 1 || len(list[0]) > 256 || strings.ContainsRune(list[0], 0) {
			return false
		}
		value := list[0]
		switch key {
		case "id":
			in.ID = value
		case "q":
			in.Query = value
		case "role":
			in.Role = value
		case "sort":
			in.Sort = value
		case "direction":
			in.Direction = value
		case "status":
			in.Status = value
		case "action":
			in.Action = value
		case "outcome":
			in.Outcome = value
		case "target":
			in.Target = value
		case "request_id":
			in.RequestID = value
		case "offset":
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || n > 1000000 {
				return false
			}
			in.Offset = n
		default:
			return false
		}
	}
	return true
}
func (a *auth) validCSRF(r *http.Request, token string) bool {
	return token != "" && len(r.Header.Values("X-CSRF-Token")) == 1 && hmac.Equal([]byte(a.csrf(token)), []byte(r.Header.Get("X-CSRF-Token")))
}

func (a *auth) serve(w http.ResponseWriter, r *http.Request, run *install.Runtime, index []byte) {
	var token string
	if cookies := r.CookiesNamed(authCookie); len(cookies) == 1 {
		token = cookies[0].Value
	}
	path := r.URL.Path
	// Machine payment callback endpoint: exempt from browser CSRF, explicitly
	// rejects browser session cookies, authenticates via raw HMAC + timestamp.
	if r.Method == "POST" {
		if chID, ok := isPaymentCallbackPath(path); ok {
			if len(r.CookiesNamed(authCookie)) > 0 {
				reject(w, 403, "session_not_allowed")
				return
			}
			a.paymentCallback(w, r, run, chID)
			return
		}
	}
	if r.Method == "GET" {
		if strings.HasPrefix(path, publicSiteAssetsPrefix) {
			a.serveSiteAsset(w, r, run)
			return
		}
		if strings.HasPrefix(path, "/checkout/demo/") && len(path) > len("/checkout/demo/") && !strings.Contains(strings.TrimPrefix(path, "/checkout/demo/"), "/") {
			a.page(w, r, run, index, token)
			return
		}
		if path == adminSiteSettingsPage {
			a.page(w, r, run, index, token)
			return
		}
		switch path {
		case "/", "/login", "/register", "/recover", "/home", "/account", "/admin", "/admin/overview", "/shop", "/orders", "/services", "/tickets", "/admin/products", "/admin/orders", "/admin/services", "/admin/upstreams", "/admin/plugins", "/admin/payments", "/admin/tickets", "/admin/announcements", "/admin/domains", "/admin/upgrade", "/wallet", "/admin/ledger", authPrefix + "session":
			a.page(w, r, run, index, token)
			return
		}
		if strings.HasPrefix(path, "/services/") && len(strings.TrimPrefix(path, "/services/")) > 0 && !strings.Contains(strings.TrimPrefix(path, "/services/"), "/") {
			a.page(w, r, run, index, token)
			return
		}
	} else if !a.validCSRF(r, token) {
		reject(w, 403, "session_required")
		return
	}
	if strings.HasPrefix(path, "/api/v1/") && (a.siteSettings(w, r, run, token) || a.upgrade(w, r, run, token) || a.domains(w, r, run, token) || a.supportContent(w, r, run, token) || a.payments(w, r, run, token) || a.plugins(w, r, run, token) || a.services(w, r, run, token) || a.money(w, r, run, token) || a.commerce(w, r, run, token)) {
		return
	}
	event, ok := routes[r.Method+" "+strings.TrimPrefix(path, "/api/v1/")]
	if !ok || !strings.HasPrefix(path, "/api/v1/") {
		reject(w, 404, "not_found")
		return
	}
	var in identity.Input
	if r.Method == "GET" {
		if !filters(r, &in) {
			reject(w, 400, "invalid_filter")
			return
		}
	} else if r.ContentLength != 0 {
		if !decode(w, r, &in, 4096) {
			return
		}
	} else if event != "session.logout" && event != "mfa.enroll" && event != "mfa.disable" && event != "mfa.regenerate" {
		reject(w, 400, "invalid_form")
		return
	}
	result, err := identity.Run(r.Context(), run.DB, run.Vault, token, event, in, func(id string) bool {
		return a.allow(r.RemoteAddr, event+"/"+id)
	})
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	if result.Clear {
		setAuth(w, "", -1)
	}
	if next := result.Cookie; next != "" {
		age := 12 * 3600
		if strings.HasPrefix(next, "c_") && len(next) == 45 {
			age = 300
		}
		setAuth(w, next, age)
		result.Body["csrf"] = a.csrf(next)
	}
	if result.Status == 204 {
		w.WriteHeader(204)
		return
	}
	respond(w, result.Status, result.Body)
}

func (a *auth) page(w http.ResponseWriter, r *http.Request, run *install.Runtime, index []byte, token string) {
	ctx := r.Context()
	account, err := identity.Session(ctx, run.DB, token)
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	siteSettings, err := site.Get(ctx, run.DB)
	if err != nil {
		reject(w, 503, "unavailable")
		return
	}
	path := r.URL.Path
	anonymous := account.ID == ""
	if path == authPrefix+"session" {
		var registration, upstreamConfigured, paymentConfigured bool
		if run.DB.QueryRowContext(ctx, `SELECT (SELECT value::boolean FROM registration_setting),
 EXISTS(SELECT FROM upstream_accounts WHERE status='enabled' AND plugin_id<>'placeholder'),
 EXISTS(SELECT FROM payment_channels WHERE status='enabled' AND secret_ref IS NOT NULL)`).Scan(&registration, &upstreamConfigured, &paymentConfigured) != nil {
			reject(w, 503, "unavailable")
			return
		}
		challenge := len(token) == 45 && strings.HasPrefix(token, "c_")
		if anonymous && !challenge {
			if len(token) == 43 {
				setAuth(w, "", -1)
				reject(w, 401, "session_required")
				return
			}
			if len(token) != 45 || !strings.HasPrefix(token, "a_") {
				token = "a_" + identity.Token()
				setAuth(w, token, 900)
			}
		}
		sessionPayload := map[string]any{"account": account, "email": account.Email, "site": siteSettings.Name,
			"mode": run.Settings.Mode, "demoTopUp": a.demoTopUp && run.Settings.Mode == "demo", "mockAllowed": run.Settings.Mode == "demo",
			"demoPaymentAllowed": run.Settings.Mode == "demo", "paymentConfigured": paymentConfigured,
			"upstreamConfigured": upstreamConfigured, "currency": run.Settings.Currency, "timezone": siteSettings.Timezone,
			"csrf": a.csrf(token), "registration": registration, "challenge": challenge}
		if a.upgradeMgr != nil && (account.Has("site.manage") || account.Has("overview.read")) {
			sessionPayload["version"] = a.upgradeMgr.CurrentBuildInfo().Version
		}
		respond(w, 200, sessionPayload)
		return
	}
	public := path == "/login" || path == "/register" || path == "/recover"
	if anonymous && !public {
		http.Redirect(w, r, "/login", 303)
		return
	}
	if !anonymous && (public || path == "/") {
		http.Redirect(w, r, "/home", 303)
		return
	}
	permissions := map[string]string{
		"/wallet": "shop.use", "/services": "service.use", "/shop": "shop.use", "/orders": "shop.use",
		"/tickets":        "ticket.use",
		"/admin/overview": "overview.read",
		"/admin/ledger":   "ledger.reconcile", "/admin/products": "catalog.manage",
		"/admin/upstreams": "catalog.manage", "/admin/orders": "order.summary",
		"/admin/plugins": "extensions.manage", "/admin/payments": "refund.review",
		"/admin/announcements": "content.manage", "/admin/domains": "site.manage", "/admin/upgrade": "site.manage",
		adminSiteSettingsPage: "site.manage",
	}
	if strings.HasPrefix(path, "/checkout/demo/") && !account.Has("shop.use") {
		reject(w, 403, "forbidden")
		return
	}
	if strings.HasPrefix(path, "/services/") && !account.Has("service.use") {
		reject(w, 403, "forbidden")
		return
	}
	if path == "/admin/services" && !account.Has("delivery.read") && !account.Has("refund.review") {
		reject(w, 403, "forbidden")
		return
	}
	if path == "/admin/tickets" && !account.Has("ticket.reply") && !account.Has("ticket.manage") {
		reject(w, 403, "forbidden")
		return
	}
	if perm := permissions[path]; perm != "" && !account.Has(perm) {
		reject(w, 403, "forbidden")
		return
	}
	if path == "/admin" && !account.Has("users.read") {
		_, err := identity.Run(ctx, run.DB, run.Vault, token, "admin.users.read", identity.Input{}, nil)
		if err != nil {
			reject(w, 503, "unavailable")
			return
		}
		reject(w, 403, "forbidden")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	rendered := site.InjectHTML(index, siteSettings)
	if account.Theme == "light" || account.Theme == "dark" || account.Theme == "system" {
		rendered = bytes.Replace(rendered, []byte("<html "), []byte(`<html data-account-mode="`+account.Theme+`" `), 1)
	}
	w.Write(rendered)
}
