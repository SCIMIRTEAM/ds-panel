// Package httpapi serves the embedded UI and the same-origin API.
package httpapi

import (
	"bytes"
	"context"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/content"
	"ds-panel/internal/extensions"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/monitor"
	"ds-panel/internal/platform"
	"ds-panel/internal/services"
	"ds-panel/web"
)

func New(c Config) http.Handler {
	mux := http.NewServeMux()
	c.register(mux)
	sandbox := extensions.NewSandbox(extensions.DefaultSandboxLimits())
	accounts := auth{productionMarket: marketProxy("production"), demoMarket: marketProxy("demo"), demoTopUp: c.DemoTopUp, key: []byte(identity.Token()), sandbox: sandbox}
	deployment := &install.Deployment{Store: c.Gate.Store, Origin: c.Access.origin}
	if _, err := deployment.Current(context.Background()); err != nil {
		log.Print(err)
	}
	mon := monitor.New(monitor.Config{DataDir: c.Gate.Store.Data, Deployment: deployment})
	if c.WorkerContext != nil {
		go consume(c.WorkerContext, deployment, sandbox)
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
	return mon.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		// Reject unexpected parameters before ServeMux could canonicalize and redirect them.
		filterable := r.Method == "GET" && (r.URL.Path == "/api/v1/orders" || r.URL.Path == "/api/v1/orders/payments" || r.URL.Path == "/api/v1/payments/checkout" || r.URL.Path == "/api/v1/services" || r.URL.Path == "/api/v1/tickets" || r.URL.Path == "/api/v1/announcements" || strings.HasPrefix(r.URL.Path, "/api/v1/admin/") || strings.HasPrefix(r.URL.Path, "/api/v1/me"))
		if r.URL.RawPath != "" || (r.URL.RawQuery != "" && !filterable) || strings.Contains(r.URL.Path, "//") || strings.Contains(r.URL.Path, "/.") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/readyz" {
			mon.Ready(w, r)
			return
		}
		if r.URL.Path == "/metrics" {
			mon.Metrics(w, r)
			return
		}
		_, isCallback := isPaymentCallbackPath(r.URL.Path)
		if r.Method == http.MethodPost && isCallback && backup.Paused(c.Gate.Store.Data) {
			reject(w, http.StatusServiceUnavailable, "restore_paused")
			return
		}
		if r.URL.Path != "/healthz" {
			if r.Method == "POST" && isCallback {
				if !c.Access.allowedMachine(r) {
					reject(w, 403, "untrusted_origin")
					return
				}
			} else if !c.Access.allowed(r) {
				reject(w, 403, "untrusted_origin")
				return
			}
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
				if r.Method == "GET" && !strings.HasPrefix(path, "/api/") && strings.Contains(r.Header.Get("Accept"), "text/html") {
					diagnostic := "DS-I301"
					if err == install.ErrOccupied {
						diagnostic = "DS-I305"
					}
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusServiceUnavailable)
					w.Write(bytes.Replace(index, []byte("<html "), []byte(`<html data-diagnostic="`+diagnostic+`" `), 1))
					return
				}
				installFailure(w, err)
				return
			}
			accounts.serve(w, r, runtime, index)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

// Recheck installation markers on each batch, including after an in-process
// installation. A site in maintenance or restore-paused isolation cannot run
// background effects.
func consume(ctx context.Context, d *install.Deployment, sandbox *extensions.Sandbox) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	defer sandbox.Close(context.Background())
	var svcWorker *services.Worker
	var boundDB any
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			batch, cancel := context.WithTimeout(ctx, 10*time.Second)
			if backup.Paused(d.Store.Data) {
				cancel()
				continue
			}
			run, err := d.Current(batch)
			if err == nil && run != nil {
				if err = (platform.Worker{DB: run.DB}).Drain(batch); err != nil && ctx.Err() == nil {
					log.Print("DS-J101: outbox processing interrupted")
				}
				if svcWorker == nil || boundDB != run.DB {
					boundDB = run.DB
					svcWorker = &services.Worker{
						DB:          run.DB,
						Registry:    upstreamRegistry(run),
						Environment: run.Settings.Mode,
					}
				}
				if err = svcWorker.Drain(batch); err != nil && ctx.Err() == nil {
					log.Print("DS-J102: upstream worker interrupted")
				}
				pluginHost := &extensions.Host{
					DB: run.DB, Vault: run.Vault, Sandbox: sandbox,
					SiteID: run.SiteID, DataDir: run.DataDir, Environment: run.Settings.Mode,
				}
				if err = pluginHost.DrainEvents(batch); err != nil && ctx.Err() == nil {
					log.Print("DS-J103: plugin event delivery interrupted")
				}
				if _, _, err = (content.Store{DB: run.DB}).SyncSchedule(batch, time.Now().UTC()); err != nil && ctx.Err() == nil {
					log.Print("DS-J104: announcement schedule sync interrupted")
				}
			}
			cancel()
		}
	}
}
