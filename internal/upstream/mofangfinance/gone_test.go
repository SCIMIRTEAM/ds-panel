package mofangfinance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDetails406IsHostGone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/host/details":
			w.Write([]byte(`{"status":406,"msg":"host not found"}`))
		default:
			t.Fatalf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s"})
	_, err := c.Host(context.Background(), "9")
	if !errors.Is(err, ErrHostGone) {
		t.Fatalf("got %v", err)
	}
}
