package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedSite(t *testing.T) {
	handler := New()
	for _, path := range []string{"/", "/install", "/mode.js", "/mark.svg", "/healthz"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("missing %s", path)
		}
		if path == "/install" && !strings.Contains(w.Body.String(), "/assets/") {
			t.Error("expected built index")
		}
	}
	for _, path := range []string{"/src/main.ts", "/state/bootstrap.json", "/assets/../state", "/install?code=ignored", "/api/v1/install/submit"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code < 400 || strings.Contains(w.Body.String(), "ignored") {
			t.Errorf("unexpected response for %s", path)
		}
	}
}
