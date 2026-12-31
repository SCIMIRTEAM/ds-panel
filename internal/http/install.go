package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"ds-panel/internal/adminpath"
	"ds-panel/internal/domains"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/upgrade"
)

const (
	prefix     = "/api/v1/install/"
	cookieName = "ds_install"
)

type Config struct {
	WorkerContext    context.Context
	DemoTopUp        bool
	DefaultAdminPath string
	Database         install.Database
	External         install.ExternalTarget
	Gate             *install.Gate
	Access           Access
	Domains          *domains.Manager
	Upgrade          *upgrade.Manager
	RenewalInterval  time.Duration
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
func reject(w http.ResponseWriter, status int, reason string) {
	respond(w, status, map[string]string{"error": reason})
}

func session(r *http.Request) string {
	cookies := r.CookiesNamed(cookieName)
	if len(cookies) != 1 {
		return ""
	}
	return cookies[0].Value
}

func (c Config) claim(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.ParseForm() != nil ||
		len(r.PostForm) != 1 || len(r.PostForm["code"]) != 1 || r.PostForm.Get("code") == "" {
		reject(w, 400, "invalid_form")
		return
	}
	id, csrf, err := c.Gate.Claim(r.PostForm.Get("code"))
	switch {
	case errors.Is(err, install.ErrBackoff):
		reject(w, 429, "backoff")
	case errors.Is(err, install.ErrStorage):
		reject(w, 503, "state_read_only")
	case err != nil:
		reject(w, 401, "invalid_code")
	default:
		http.SetCookie(w, &http.Cookie{
			Name: cookieName, Value: id, Path: prefix, MaxAge: int(install.Lifetime.Seconds()),
			HttpOnly: true, Secure: c.Access.secureInstallCookie(r), SameSite: http.SameSiteLaxMode,
		})
		respond(w, 200, map[string]string{"phase": "checking", "csrf": csrf})
	}
}

func (c Config) protected(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("X-CSRF-Token")) != 1 || !c.Gate.Authorized(session(r), r.Header.Get("X-CSRF-Token")) {
			reject(w, 403, "session_required")
			return
		}
		next(w, r)
	}
}

func (c Config) register(mux *http.ServeMux, onInstalled func(context.Context)) {
	pre := auth{key: []byte(identity.Token())}
	mux.HandleFunc("GET "+prefix+"status", func(w http.ResponseWriter, r *http.Request) {
		phase, csrf := c.Gate.Status(session(r))
		response := map[string]string{"phase": phase}
		if phase == install.Ready {
			anonymous := identity.Token()
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: anonymous, Path: prefix, HttpOnly: true, Secure: c.Access.secureInstallCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: 900})
			response["claimCsrf"] = pre.csrf(anonymous)
		}
		if csrf != "" {
			response["csrf"] = csrf
		}
		respond(w, 200, response)
	})
	mux.HandleFunc("POST "+prefix+"claim", func(w http.ResponseWriter, r *http.Request) {
		if !pre.validCSRF(r, session(r)) {
			reject(w, 403, "session_required")
			return
		}
		c.claim(w, r)
	})
	inspector := install.Inspector{Store: c.Gate.Store, Database: c.Database, Origin: c.Access.origin, BehindProxy: c.Access.proxy.IsValid()}
	busy := make(chan struct{}, 1)
	mux.HandleFunc("POST "+prefix+"checks", c.protected(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 {
			reject(w, 400, "unexpected_input")
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			reject(w, 429, "busy")
			return
		}
		checks := inspector.Run(r.Context())
		external := c.External.Address != "" && c.External.Name != ""
		for i, check := range checks {
			if external && check.ID == "database" && check.Status == install.Block {
				checks[i] = install.Check{ID: "database", Title: "随包数据库", Status: install.Warn, Reason: "随包数据库不可用。已授权外部数据库。", Fix: "在下一步填写已授权的外部数据库并验证连接。"}
			}
		}
		defaultAdmin := adminpath.Default
		if normalized, err := adminpath.Validate(c.DefaultAdminPath); err == nil {
			defaultAdmin = normalized
		}
		respond(w, 200, map[string]any{"checks": checks, "external": external, "origin": c.Access.origin, "defaultAdminPath": defaultAdmin})
	}))

	flow := &install.Flow{Gate: c.Gate, Origin: c.Access.origin, Bundled: c.Database, External: c.External, Domains: c.Domains}
	mux.HandleFunc("POST "+prefix+"database", c.protected(func(w http.ResponseWriter, r *http.Request) {
		var in install.DatabaseInput
		if !decode(w, r, &in, 96<<10) {
			return
		}
		ref, err := flow.CheckDatabase(r.Context(), session(r), r.Header.Get("X-CSRF-Token"), in)
		if err != nil {
			installFailure(w, err)
			return
		}
		respond(w, 200, map[string]string{"databaseId": ref})
	}))
	mux.HandleFunc("POST "+prefix+"domain", c.protected(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DatabaseID string `json:"databaseId"`
			Domain     string `json:"domain"`
		}
		if !decode(w, r, &in, 2048) {
			return
		}
		// ACME may wait for multiple CA polls. Limit this extension to this protected operation.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(100 * time.Second))
		origin, err := flow.BindDomain(r.Context(), session(r), r.Header.Get("X-CSRF-Token"), in.DatabaseID, in.Domain)
		if err != nil {
			installFailure(w, err)
			return
		}
		respond(w, 200, map[string]string{"origin": origin})
	}))
	mux.HandleFunc("POST "+prefix+"admin-path", c.protected(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DatabaseID string `json:"databaseId"`
			AdminPath  string `json:"adminPath"`
		}
		if !decode(w, r, &in, 512) {
			return
		}
		normalized, err := flow.CheckAdminPath(session(r), r.Header.Get("X-CSRF-Token"), in.DatabaseID, in.AdminPath)
		if err != nil {
			installFailure(w, err)
			return
		}
		respond(w, 200, map[string]string{"adminPath": normalized})
	}))
	mux.HandleFunc("POST "+prefix+"site", c.protected(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DatabaseID string `json:"databaseId"`
			install.SiteInput
		}
		if !decode(w, r, &in, 4096) {
			return
		}
		review, err := flow.Prepare(r.Context(), session(r), r.Header.Get("X-CSRF-Token"), in.DatabaseID, in.SiteInput)
		if err != nil {
			installFailure(w, err)
			return
		}
		respond(w, 200, review)
	}))
	mux.HandleFunc("POST "+prefix+"submit", c.protected(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RequestID string `json:"requestId"`
		}
		if !decode(w, r, &in, 256) {
			return
		}
		err := flow.Submit(r.Context(), session(r), r.Header.Get("X-CSRF-Token"), in.RequestID)
		if err != nil {
			installFailure(w, err)
			return
		}
		if onInstalled != nil {
			onInstalled(r.Context())
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: prefix, MaxAge: -1, HttpOnly: true, Secure: c.Access.secureInstallCookie(r), SameSite: http.SameSiteLaxMode})
		host := c.Domains.Snapshot().PrimaryHost
		if host == "" {
			reject(w, 503, "https_unavailable")
			return
		}
		redirect := httpsRedirectURL(host, c.Domains.HTTPSListen(), "/login")
		adminPath, err := c.Gate.Store.GetAdminPath(r.Context())
		if err != nil || adminPath == "" {
			adminPath = adminpath.Default
		}
		adminURL := httpsRedirectURL(host, c.Domains.HTTPSListen(), adminPath)
		respond(w, 201, map[string]string{"redirect": redirect, "adminPath": adminPath, "adminUrl": adminURL})
	}))
}

func decode(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err != nil || media != "application/json" || dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		reject(w, 400, "invalid_form")
		return false
	}
	return true
}

func installFailure(w http.ResponseWriter, err error) {
	var input install.ErrInput
	switch {
	case errors.Is(err, install.ErrRecovery):
		reject(w, 503, "DS-I302")
	case errors.Is(err, install.ErrOccupied):
		reject(w, 503, "DS-I305")
	case errors.Is(err, install.ErrInput("conflict")):
		reject(w, 409, "conflict")
	case errors.As(err, &input):
		reject(w, 422, string(input))
	default:
		reject(w, 503, "DS-I301")
	}
}
