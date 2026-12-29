// Package httpapi serves the embedded UI and the same-origin API.
package httpapi

import (
	"context"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"ds-panel/internal/install"
	"ds-panel/web"
)

func New(c Config) http.Handler {
	mux := http.NewServeMux()
	c.register(mux)
	deployment := &install.Deployment{Store: c.Gate.Store, Origin: c.Access.origin}
	if _, err := deployment.Current(context.Background()); err != nil {
		log.Print(install.ErrMaintenance)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true}`))
	})
	files := web.Dist()
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic("missing built web/index.html")
	}
	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if c.Gate.Store.Phase(time.Now()) != install.Closed {
			http.Redirect(w, r, "/install", http.StatusTemporaryRedirect)
			return
		}
		serveIndex(w, r)
	})
	mux.HandleFunc("GET /install", serveIndex)
	mux.HandleFunc("GET /install/{$}", serveIndex)
	static := http.FileServerFS(files)
	for _, pattern := range []string{"GET /assets/{file}", "GET /mark.svg", "GET /mode.js"} {
		mux.Handle(pattern, static)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		// Reject unexpected parameters before ServeMux could canonicalize and redirect them.
		if r.URL.RawPath != "" || r.URL.RawQuery != "" || strings.Contains(r.URL.Path, "//") || strings.Contains(r.URL.Path, "/.") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path != "/healthz" && !c.Access.allowed(r) {
			reject(w, 403, "untrusted_origin")
			return
		}
		path := r.URL.Path
		if path == "/healthz" || strings.HasPrefix(path, "/assets/") || path == "/mark.svg" || path == "/mode.js" {
			mux.ServeHTTP(w, r)
			return
		}
		runtime, err := deployment.Current(r.Context())
		if runtime != nil || err != nil {
			if path == prefix+"submit" && r.Method == "POST" {
				reject(w, 409, "conflict")
				return
			}
			if err != nil {
				reject(w, 503, "DS-I301")
				return
			}
			if path == "/" && r.Method == "GET" {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			if path == "/login" && r.Method == "GET" {
				serveIndex(w, r)
				return
			}
			w.WriteHeader(404)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
