package httpapi

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"

	"ds-panel/internal/install"
)

const (
	prefix     = "/api/v1/install/"
	cookieName = "ds_install"
)

type Config struct {
	Database install.Database
	Gate     *install.Gate
	Access   Access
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
			HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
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

func (c Config) register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+prefix+"status", func(w http.ResponseWriter, r *http.Request) {
		phase, csrf := c.Gate.Status(session(r))
		response := map[string]string{"phase": phase}
		if csrf != "" {
			response["csrf"] = csrf
		}
		respond(w, 200, response)
	})
	mux.HandleFunc("POST "+prefix+"claim", c.claim)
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
		respond(w, 200, map[string]any{"checks": inspector.Run(r.Context())})
	}))
}
