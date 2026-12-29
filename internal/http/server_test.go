package httpapi

import (
	"ds-panel/internal/install"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedSite(t *testing.T) {
	access, _ := ParseAccess("http://127.0.0.1", "")
	handler := New(Config{Gate: install.NewGate(install.Store{}), Access: access})
	request := func(path string) *http.Request {
		r := httptest.NewRequest("GET", "http://127.0.0.1"+path, nil)
		r.RemoteAddr = "127.0.0.1:4242"
		return r
	}
	for _, path := range []string{"/", "/install", "/mode.js", "/mark.svg", "/healthz"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request(path))
		if w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("missing %s", path)
		}
		if path == "/install" && !strings.Contains(w.Body.String(), "/assets/") {
			t.Error("expected built index")
		}
	}
	for _, path := range []string{"/src/main.ts", "/state/bootstrap.json", "/assets/../state", "/install?code=ignored", "/api/v1/install/submit"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request(path))
		if w.Code < 400 || strings.Contains(w.Body.String(), "ignored") {
			t.Errorf("unexpected response for %s", path)
		}
	}
}
