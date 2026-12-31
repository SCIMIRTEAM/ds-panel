// Package httpapi serves the embedded UI and the same-origin API.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/catalog"
	"ds-panel/internal/content"
	"ds-panel/internal/domains"
	"ds-panel/internal/extensions"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/monitor"
	"ds-panel/internal/platform"
	"ds-panel/internal/services"
	"ds-panel/internal/site"
	"ds-panel/internal/upgrade"
	"ds-panel/web"
)

func New(c Config) http.Handler {
	mux := http.NewServeMux()
	domainMgr := c.Domains
	if domainMgr == nil {
		domainMgr = domains.NewManager(domains.Config{TLSMode: "off"})
	}
	c.Domains = domainMgr
	upgradeMgr := c.Upgrade
	if upgradeMgr == nil {
		upgradeMgr = upgrade.NewManager(upgrade.ConfigFromEnv(c.Gate.Store, "", nil))
	}
	sandbox := extensions.NewSandbox(extensions.DefaultSandboxLimits())
	accounts := auth{
		productionMarket: marketProxy("production"),
		demoMarket:       marketProxy("demo"),
		demoTopUp:        c.DemoTopUp,
		key:              []byte(identity.Token()),
		sandbox:          sandbox,
		access:           c.Access,
		domainMgr:        domainMgr,
		upgradeMgr:       upgradeMgr,
	}
	deployment := &install.Deployment{Store: c.Gate.Store, Origin: c.Access.origin}
	refreshDomains := func(ctx context.Context) {
		if run, err := deployment.Current(ctx); err == nil && run != nil {
			if err := domainMgr.Refresh(ctx, run.DB, run.Vault); err != nil {
				log.Printf("DS-D101: domain snapshot refresh failed: %v", err)
			}
			upgradeMgr.RecordServerMeta()
		}
	}
	c.register(mux, refreshDomains)
	if run, err := deployment.Current(context.Background()); err != nil {
		log.Print(err)
	} else if run != nil {
		if err := domainMgr.Refresh(context.Background(), run.DB, run.Vault); err != nil {
			log.Printf("DS-D101: domain snapshot refresh failed: %v", err)
		}
	}
	mon := monitor.New(monitor.Config{DataDir: c.Gate.Store.Data, Deployment: deployment})
	if c.WorkerContext != nil {
		renewalInterval := c.RenewalInterval
		if renewalInterval <= 0 {
			renewalInterval = 6 * time.Hour
		}
		go accounts.consume(c.WorkerContext, deployment, sandbox, domainMgr, renewalInterval)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("GET "+publicSitePath, func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, site.Defaults())
	})
	files := web.Dist()
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic("missing built web/index.html")
	}
	adminIndex, err := fs.ReadFile(files, "admin.html")
	if err != nil {
		panic("missing built web/admin.html")
	}
	accounts.adminIndex = adminIndex
	accounts.assetsFS = files
	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/install" || r.URL.Path == "/install/" {
			// Only the wizard probes the issued site's TLS listener, without credentials.
			w.Header().Set("Content-Security-Policy", w.Header().Get("Content-Security-Policy")+"; connect-src 'self' https:")
		}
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
	// Resolve the portal/wizard entry assets and brand mark once. Admin-only
	// chunks are served exclusively under the configured admin prefix.
	portalAssets := extractIndexAssets(files, index)
	wizardAssets := portalAssets
	static := http.FileServerFS(files)
	for _, pattern := range []string{"GET /assets/{file}", "GET /mark.svg", "GET /mode.js"} {
		mux.Handle(pattern, static)
	}
	return mon.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; script-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")

		// Handle ACME HTTP-01 challenges BEFORE "/." rejection and Access checks.
		if domains.IsACMEChallengePath(r.URL.Path) {
			if r.URL.RawPath != "" || r.URL.RawQuery != "" || strings.Contains(r.URL.Path, "//") || strings.Contains(r.URL.Path, "..") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			domainMgr.HTTPChallengeHandler(w, r)
			return
		}

		// Reject unexpected parameters before ServeMux could canonicalize and redirect them.
		filterable := r.Method == "GET" && (r.URL.Path == "/api/v1/orders" || r.URL.Path == "/api/v1/orders/payments" || r.URL.Path == "/api/v1/payments/checkout" || r.URL.Path == "/api/v1/services" || strings.HasPrefix(r.URL.Path, "/api/v1/services/") || r.URL.Path == "/api/v1/tickets" || r.URL.Path == "/api/v1/announcements" || strings.HasPrefix(r.URL.Path, "/api/v1/admin/") || strings.HasPrefix(r.URL.Path, "/api/v1/me") || strings.HasPrefix(r.URL.Path, publicSiteAssetsPrefix))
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

		snap := domainMgr.Snapshot()
		isHTTPS := c.Access.isHTTPSRequest(r)
		if isHTTPS && snap.Settings.HSTSEnabled {
			w.Header().Set("Strict-Transport-Security", "max-age="+strconv.Itoa(snap.Settings.HSTSMaxAge))
		}

		if r.URL.Path != "/healthz" {
			if reqHost, reqPort, ok := parseHostHeader(r.Host); ok && portAllowed(reqPort, isHTTPS, domainMgr) {
				if dom, bound := snap.Domains[reqHost]; bound {
					// HTTP -> HTTPS redirect in auto-TLS mode when ForceHTTPS is enabled.
					if !isHTTPS && domainMgr.TLSMode() == "auto" && snap.Settings.ForceHTTPS {
						target := httpsRedirectURL(dom.Host, domainMgr.HTTPSListen(), r.URL.RequestURI())
						code := http.StatusMovedPermanently
						if r.Method != http.MethodGet && r.Method != http.MethodHead {
							code = http.StatusPermanentRedirect
						}
						http.Redirect(w, r, target, code)
						return
					}
					// Non-primary -> primary 301 redirect over HTTPS when RedirectToPrimary is enabled.
					if isHTTPS && snap.Settings.RedirectToPrimary && snap.PrimaryHost != "" && dom.Host != snap.PrimaryHost {
						httpsAddr := ""
						if domainMgr.TLSMode() == "auto" {
							httpsAddr = domainMgr.HTTPSListen()
						}
						target := httpsRedirectURL(snap.PrimaryHost, httpsAddr, r.URL.RequestURI())
						http.Redirect(w, r, target, http.StatusMovedPermanently)
						return
					}
				}
			}
		}

		_, isCallback := isPaymentCallbackPath(r.URL.Path)
		if r.Method == http.MethodPost && isCallback && backup.Paused(c.Gate.Store.Data) {
			reject(w, http.StatusServiceUnavailable, "restore_paused")
			return
		}
		if r.Method == http.MethodPost && isCallback && upgrade.Paused(c.Gate.Store.Data) {
			reject(w, http.StatusServiceUnavailable, "upgrade_in_progress")
			return
		}
		if r.URL.Path != "/healthz" {
			if r.Method == "POST" && isCallback {
				if !c.Access.allowedMachineWithDomains(r, domainMgr) {
					reject(w, 403, "untrusted_origin")
					return
				}
			} else if !c.Access.allowedWithDomains(r, domainMgr) {
				// Never pass a request admitted only for setup to accounts. The
				// installation may finish concurrently with this request.
				if wizardRequest(r, wizardAssets) && c.Access.allowedDirectInstall(r, domainMgr) &&
					c.Gate.Store.Phase(time.Now()) != install.Closed {
					mux.ServeHTTP(w, r)
					return
				}
				reject(w, 403, "untrusted_origin")
				return
			}
		}
		path := r.URL.Path
		if path == "/healthz" || path == "/mark.svg" || path == "/mode.js" {
			mux.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(path, "/assets/") {
			if !portalAssets[path] {
				reject(w, 404, "not_found")
				return
			}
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

func wizardRequest(r *http.Request, assets map[string]bool) bool {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		return false
	}
	switch r.Method {
	case http.MethodGet:
		return r.URL.Path == "/install" || r.URL.Path == "/install/" ||
			r.URL.Path == prefix+"status" || r.URL.Path == publicSitePath || assets[r.URL.Path]
	case http.MethodPost:
		switch r.URL.Path {
		case prefix + "claim", prefix + "checks", prefix + "database", prefix + "domain", prefix + "admin-path", prefix + "site", prefix + "submit":
			return true
		}
	}
	return false
}

func httpsRedirectURL(host, httpsListen, requestURI string) string {
	targetHost := host
	if port := listenPort(httpsListen); port != "" && port != "443" {
		targetHost = net.JoinHostPort(host, port)
	}
	if requestURI == "" {
		requestURI = "/"
	}
	return "https://" + targetHost + requestURI
}

// Recheck installation markers on each batch, including after an in-process
// installation. A site in maintenance or restore-paused isolation cannot run
// background effects.
func (a *auth) consume(ctx context.Context, d *install.Deployment, sandbox *extensions.Sandbox, domainMgr *domains.Manager, renewalInterval time.Duration) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	defer sandbox.Close(context.Background())
	var svcWorker *services.Worker
	var boundDB any
	// Keep slow directory calls off the delivery worker.
	catalogWorker := make(chan struct{}, 1)
	defer func() { catalogWorker <- struct{}{} }()
	var lastDomainRefresh time.Time
	var lastRenewCheck time.Time
	periodicSyncWorker := make(chan struct{}, 1)
	defer func() { periodicSyncWorker <- struct{}{} }()
	var lastPeriodicSync time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			batch, cancel := context.WithTimeout(ctx, 10*time.Second)
			if backup.Paused(d.Store.Data) || upgrade.Paused(d.Store.Data) {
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
						Registry:    a.registry(run),
						Environment: run.Settings.Mode,
					}
					lastPeriodicSync = time.Now()
					if domainMgr != nil {
						_ = domainMgr.Refresh(batch, run.DB, run.Vault)
						lastDomainRefresh = time.Now()
					}
				}
				if err = svcWorker.Drain(batch); err != nil && ctx.Err() == nil {
					log.Print("DS-J102: upstream worker interrupted")
				}
				nowForSync := time.Now()
				if nowForSync.Sub(lastPeriodicSync) >= time.Minute {
					lastPeriodicSync = nowForSync
					select {
					case periodicSyncWorker <- struct{}{}:
						go func(w *services.Worker) {
							defer func() { <-periodicSyncWorker }()
							syncCtx, stop := context.WithTimeout(ctx, 3*time.Minute)
							defer stop()
							if err := w.RunScheduledSync(syncCtx); err != nil && ctx.Err() == nil {
								log.Print("DS-J107: scheduled instance synchronization interrupted")
							}
						}(svcWorker)
					default:
					}
				}
				pluginHost := &extensions.Host{
					DB: run.DB, Vault: run.Vault, Sandbox: sandbox,
					SiteID: run.SiteID, DataDir: run.DataDir, Environment: run.Settings.Mode,
				}
				select {
				case catalogWorker <- struct{}{}:
					go func(f catalog.Fetcher) {
						defer func() { <-catalogWorker }()
						if err := f.Due(ctx); err != nil && ctx.Err() == nil {
							log.Print("DS-J106: catalog synchronization interrupted")
						}
					}(catalogFetcher(run, pluginHost, svcWorker.Registry))
				default:
				}
				if err = pluginHost.DrainEvents(batch); err != nil && ctx.Err() == nil {
					log.Print("DS-J103: plugin event delivery interrupted")
				}
				if _, _, err = (content.Store{DB: run.DB}).SyncSchedule(batch, time.Now().UTC()); err != nil && ctx.Err() == nil {
					log.Print("DS-J104: announcement schedule sync interrupted")
				}
				if domainMgr != nil {
					now := time.Now()
					if now.Sub(lastDomainRefresh) >= 30*time.Second {
						_ = domainMgr.Refresh(batch, run.DB, run.Vault)
						lastDomainRefresh = now
					}
					if lastRenewCheck.IsZero() || now.Sub(lastRenewCheck) >= renewalInterval {
						lastRenewCheck = now
						renewCtx, renewCancel := context.WithTimeout(ctx, 2*time.Minute)
						events, rerr := domainMgr.RenewDue(renewCtx, run.DB, run.Vault)
						if rerr != nil && ctx.Err() == nil {
							log.Print("DS-J105: certificate renewal check interrupted")
						}
						for _, ev := range events {
							outcome := "success"
							meta := map[string]any{"host": ev.Host, "auto": true}
							if !ev.Success {
								outcome = "failure"
								if ev.Error != "" {
									meta["error"] = ev.Error
								}
							}
							metaJSON, _ := json.Marshal(meta)
							_, _ = run.DB.ExecContext(renewCtx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES('domain.cert_renew',$1,$2,gen_random_uuid(),$3::jsonb)`, ev.DomainID, outcome, string(metaJSON))
						}
						renewCancel()
					}
				}
			}
			cancel()
		}
	}
}
