package monitor

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestWrapAndMetricsAuthAndLabels(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "nonexistent-data-dir")
	m := New(Config{DataDir: dataDir, MetricsToken: "test-metrics-token-123456"})
	h := m.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("ok"))
		case "/bad":
			w.WriteHeader(http.StatusTeapot)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	for _, p := range []string{"/ok", "/ok", "/bad", "/err"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
	}
	weird := httptest.NewRequest("WEIRD-METHOD-123", "/ok", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, weird)

	mw := httptest.NewRecorder()
	m.Metrics(mw, httptest.NewRequest("GET", "/metrics", nil))
	if mw.Code != http.StatusUnauthorized || strings.Contains(mw.Body.String(), "ds_panel_") {
		t.Fatalf("unauthenticated metrics leaked: %d %s", mw.Code, mw.Body.String())
	}

	bad := httptest.NewRequest("GET", "/metrics", nil)
	bad.Header.Set("Authorization", "Bearer wrong-token")
	badW := httptest.NewRecorder()
	m.Metrics(badW, bad)
	if badW.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer accepted: %d", badW.Code)
	}

	okReq := httptest.NewRequest("GET", "/metrics", nil)
	okReq.Header.Set("Authorization", "Bearer test-metrics-token-123456")
	okW := httptest.NewRecorder()
	m.Metrics(okW, okReq)
	if okW.Code != http.StatusOK || okW.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("authorized metrics failed: %d %s", okW.Code, okW.Header().Get("Content-Type"))
	}
	body := okW.Body.String()
	if strings.Contains(body, dataDir) {
		t.Fatal("metrics leaked internal path")
	}
	for _, want := range []string{
		"ds_panel_up 1", "ds_panel_ready 0", "ds_panel_db_up 0",
		`ds_panel_http_requests_total{method="GET",status_class="2xx"} 2`,
		`ds_panel_http_requests_total{method="GET",status_class="4xx"} 1`,
		`ds_panel_http_requests_total{method="GET",status_class="5xx"} 1`,
		`ds_panel_http_requests_total{method="OTHER",status_class="2xx"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing metric line %q in output:\n%s", want, body)
		}
	}

	rw := httptest.NewRecorder()
	m.Ready(rw, httptest.NewRequest("GET", "/readyz", nil))
	if rw.Code != http.StatusServiceUnavailable || !strings.Contains(rw.Body.String(), `"not_installed"`) || strings.Contains(rw.Body.String(), dataDir) {
		t.Fatalf("unexpected readyz response: %d %s", rw.Code, rw.Body.String())
	}
}
