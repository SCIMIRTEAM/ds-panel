package httpapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/identity"
	"ds-panel/internal/install"
)

const authCookie = "__Host-ds_session"
const authPrefix = "/api/v1/auth/"

type auth struct {
	key      []byte
	mu       sync.Mutex
	until    time.Time
	attempts map[string]int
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
func (a *auth) serve(w http.ResponseWriter, r *http.Request, run *install.Runtime, index []byte) {
	ctx := r.Context()
	token := ""
	if cookies := r.CookiesNamed(authCookie); len(cookies) == 1 && len(cookies[0].Value) == 43 {
		token = cookies[0].Value
	}
	path := r.URL.Path
	switch {
	case r.Method == "GET" && (path == "/" || path == "/login" || path == "/home" || path == authPrefix+"session"):
		account, err := identity.Session(ctx, run.DB, token)
		if err != nil {
			reject(w, 503, "DS-I301")
			return
		}
		if path == authPrefix+"session" {
			if account.Email == "" {
				token = identity.Token()
				setAuth(w, token, 900)
			}
			respond(w, 200, map[string]string{"email": account.Email, "site": run.Settings.Name, "mode": run.Settings.Mode, "csrf": a.csrf(token)})
			return
		}
		target := "/login"
		if account.Email != "" {
			target = "/home"
		}
		if path != target {
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if account.Theme == "light" || account.Theme == "dark" || account.Theme == "system" {
			index = bytes.Replace(index, []byte("<html "), []byte(`<html data-account-mode="`+account.Theme+`" `), 1)
		}
		w.Write(index)
	case r.Method == "POST" && (path == authPrefix+"login" || path == authPrefix+"logout" || path == authPrefix+"theme"):
		if token == "" || len(r.Header.Values("X-CSRF-Token")) != 1 || !hmac.Equal([]byte(a.csrf(token)), []byte(r.Header.Get("X-CSRF-Token"))) {
			reject(w, 403, "session_required")
			return
		}
		if path == authPrefix+"theme" {
			var in struct {
				Theme string `json:"theme"`
			}
			if !decode(w, r, &in, 100) {
				return
			}
			if identity.SetTheme(ctx, run.DB, token, in.Theme) != nil {
				reject(w, 403, "session_required")
				return
			}
			w.WriteHeader(204)
			return
		}
		if path == authPrefix+"logout" {
			if r.ContentLength != 0 || identity.Logout(ctx, run.DB, token) != nil {
				reject(w, 403, "session_required")
				return
			}
			setAuth(w, "", -1)
			w.WriteHeader(204)
			return
		}
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if !decode(w, r, &in, 2048) {
			return
		}
		if !a.allow(r.RemoteAddr, in.Email) {
			reject(w, 429, "backoff")
			return
		}
		next, err := identity.Login(ctx, run.DB, in.Email, in.Password, token)
		if err != nil {
			reject(w, 401, "invalid_credentials")
			return
		}
		setAuth(w, next, 12*3600)
		respond(w, 200, map[string]string{"csrf": a.csrf(next)})
	default:
		reject(w, 404, "not_found")
	}
}
