// Package httpapi serves the embedded UI and the same-origin API.
package httpapi

import (
	"io/fs"
	"net/http"
	"strings"

	"ds-panel/internal/install"
	"ds-panel/web"
	"time"
)

func New(c Config) http.Handler {
	mux := http.NewServeMux()
	c.register(mux)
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
		if r.URL.RawQuery != "" || strings.Contains(r.URL.Path, "//") || strings.Contains(r.URL.Path, "/.") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path != "/healthz" && !c.Access.allowed(r) {
			reject(w, 403, "untrusted_origin")
			return
		}
		mux.ServeHTTP(w, r)
	})
}
