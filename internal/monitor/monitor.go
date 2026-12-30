// Package monitor provides readiness and authenticated Prometheus metrics without
// exposing DSNs, credentials, filesystem paths or high-cardinality labels.
package monitor

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
)

type Config struct {
	DataDir       string
	Deployment    *install.Deployment
	MetricsToken  string
	SessionCookie string
	Now           func() time.Time
}

type Monitor struct {
	cfg    Config
	mu     sync.Mutex
	counts map[string]int64 // key: method + "\x00" + statusClass
}

func New(cfg Config) *Monitor {
	if cfg.MetricsToken == "" {
		cfg.MetricsToken = os.Getenv("METRICS_TOKEN")
	}
	if cfg.SessionCookie == "" {
		cfg.SessionCookie = "__Host-ds_session"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Monitor{cfg: cfg, counts: map[string]int64{}}
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (m *Monitor) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		m.mu.Lock()
		m.counts[normalizeMethod(r.Method)+"\x00"+statusClass(sw.status)]++
		m.mu.Unlock()
	})
}

func normalizeMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "OTHER"
	}
}

func statusClass(code int) string {
	switch {
	case code >= 100 && code < 200:
		return "1xx"
	case code >= 200 && code < 300:
		return "2xx"
	case code >= 300 && code < 400:
		return "3xx"
	case code >= 400 && code < 500:
		return "4xx"
	default:
		return "5xx"
	}
}

func (m *Monitor) readiness(ctx context.Context) (bool, string) {
	if backup.Paused(m.cfg.DataDir) {
		return false, "restore_paused"
	}
	if m.cfg.Deployment == nil {
		return false, "not_installed"
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	run, err := m.cfg.Deployment.Current(cctx)
	if err == nil && run != nil {
		if err := run.DB.PingContext(cctx); err != nil {
			return false, "database_unavailable"
		}
		return true, ""
	}
	if err == nil && run == nil {
		return false, "not_installed"
	}
	if hasInstallEvidence(m.cfg.DataDir) {
		if m.cfg.Deployment.NeedsMigration(cctx) {
			return false, "migration_required"
		}
		return false, "database_unavailable"
	}
	return false, "not_installed"
}

func hasInstallEvidence(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	for _, rel := range []string{"state/install.lock", "state/runtime.enc"} {
		if _, err := os.Lstat(filepath.Join(dataDir, filepath.FromSlash(rel))); err == nil {
			return true
		}
	}
	return false
}

func (m *Monitor) Ready(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "method_not_allowed"})
		return
	}
	ready, reason := m.readiness(r.Context())
	if ready {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ready":true}`))
		return
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{"ready": false, "reason": reason})
}

func (m *Monitor) authorize(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "" {
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") && m.cfg.MetricsToken != "" &&
			subtle.ConstantTimeCompare([]byte(parts[1]), []byte(m.cfg.MetricsToken)) == 1 {
			return true
		}
	}
	cookies := r.CookiesNamed(m.cfg.SessionCookie)
	if len(cookies) == 1 && m.cfg.Deployment != nil {
		cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		run, err := m.cfg.Deployment.Current(cctx)
		if err == nil && run != nil {
			acc, err := identity.Session(cctx, run.DB, cookies[0].Value)
			if err == nil && acc.ID != "" {
				if acc.Has("users.manage") || acc.Has("owner.manage") {
					return true
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"forbidden"}`))
				return false
			}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	return false
}

func (m *Monitor) Metrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !m.authorize(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	paused := backup.Paused(m.cfg.DataDir)
	ready, _ := m.readiness(ctx)
	dbUp := false
	var run *install.Runtime
	if m.cfg.Deployment != nil {
		cctx, ccancel := context.WithTimeout(ctx, 3*time.Second)
		run, _ = m.cfg.Deployment.Current(cctx)
		ccancel()
		if run != nil {
			dbUp = run.DB.PingContext(ctx) == nil
		}
	}

	var pendingOrders, outboxBacklog, upstreamPending, paymentSuspense, ledgerFrozen int64
	var oldestOrderAge float64
	if dbUp && run != nil {
		db := run.DB
		_ = db.QueryRowContext(ctx, "SELECT count(*) FROM orders WHERE pay_state='unpaid'").Scan(&pendingOrders)
		_ = db.QueryRowContext(ctx, "SELECT coalesce(extract(epoch FROM clock_timestamp() - min(created_at)), 0)::float8 FROM orders WHERE pay_state='unpaid'").Scan(&oldestOrderAge)
		_ = db.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE status IN ('queued','running')").Scan(&outboxBacklog)
		_ = db.QueryRowContext(ctx, "SELECT count(*) FROM service_operations WHERE state IN ('queued','running','pending','checking','uncertain')").Scan(&upstreamPending)
		_ = db.QueryRowContext(ctx, "SELECT count(*) FROM payments p WHERE p.state IN ('suspense','mismatch') AND NOT EXISTS (SELECT 1 FROM refunds r WHERE r.payment_id=p.id AND r.state='succeeded')").Scan(&paymentSuspense)
		var frozen bool
		if err := db.QueryRowContext(ctx, "SELECT coalesce(bool_or(frozen), false) FROM ledger_control").Scan(&frozen); err == nil && frozen {
			ledgerFrozen = 1
		}
	}

	var lastBackupTS, lastBackupAge float64
	if info, ok := backup.ReadLastBackup(m.cfg.DataDir); ok {
		lastBackupTS = float64(info.LastBackupAt.Unix())
		lastBackupAge = m.cfg.Now().UTC().Sub(info.LastBackupAt).Seconds()
		if lastBackupAge < 0 {
			lastBackupAge = 0
		}
	}

	m.mu.Lock()
	snapshot := make(map[string]int64, len(m.counts))
	for k, v := range m.counts {
		snapshot[k] = v
	}
	m.mu.Unlock()
	keys := make([]string, 0, len(snapshot))
	for k := range snapshot {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	gauge := func(name, help string, value any) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n%s %v\n", name, help, name, name, value)
	}
	gauge("ds_panel_up", "Whether the DS-Panel process is serving requests.", 1)
	gauge("ds_panel_ready", "Whether the site is ready to serve traffic.", boolGauge(ready))
	gauge("ds_panel_restore_paused", "Whether the site is paused after an isolated restore.", boolGauge(paused))
	gauge("ds_panel_db_up", "Whether the application database is reachable.", boolGauge(dbUp))
	gauge("ds_panel_pending_orders_count", "Count of currently unpaid pending orders.", pendingOrders)
	gauge("ds_panel_oldest_pending_order_age_seconds", "Age in seconds of the oldest unpaid pending order (0 when none).", strconv.FormatFloat(oldestOrderAge, 'f', -1, 64))
	gauge("ds_panel_outbox_backlog_count", "Count of queued or running outbox jobs.", outboxBacklog)
	gauge("ds_panel_upstream_pending_operations_count", "Count of pending upstream operations.", upstreamPending)
	gauge("ds_panel_payment_suspense_count", "Count of payments in suspense or mismatch awaiting reconciliation.", paymentSuspense)
	gauge("ds_panel_ledger_frozen", "Whether the ledger is frozen.", ledgerFrozen)
	gauge("ds_panel_last_backup_timestamp_seconds", "Unix timestamp of the most recent recorded backup (0 when none).", strconv.FormatFloat(lastBackupTS, 'f', -1, 64))
	gauge("ds_panel_last_backup_age_seconds", "Age in seconds of the most recent recorded backup (0 when none).", strconv.FormatFloat(lastBackupAge, 'f', -1, 64))

	b.WriteString("# HELP ds_panel_http_requests_total Total HTTP requests processed, partitioned by method and status class.\n")
	b.WriteString("# TYPE ds_panel_http_requests_total counter\n")
	for _, k := range keys {
		method, class, _ := strings.Cut(k, "\x00")
		fmt.Fprintf(&b, "ds_panel_http_requests_total{method=%q,status_class=%q} %d\n", method, class, snapshot[k])
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func boolGauge(v bool) int {
	if v {
		return 1
	}
	return 0
}
