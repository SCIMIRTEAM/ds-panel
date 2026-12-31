package mofangfinance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestLegacyPayFallbackToInvoicePay(t *testing.T) {
	for _, tc := range []struct {
		name         string
		applyStatus  int
		wantFallback bool
		wantErr      bool
	}{
		{name: "404 falls back", applyStatus: http.StatusNotFound, wantFallback: true, wantErr: false},
		{name: "405 falls back", applyStatus: http.StatusMethodNotAllowed, wantFallback: true, wantErr: false},
		{name: "500 does not fall back", applyStatus: http.StatusInternalServerError, wantFallback: false, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var invoicePayHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/zjmf_api_login":
					json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
				case "/apply_credit":
					w.WriteHeader(tc.applyStatus)
					json.NewEncoder(w).Encode(map[string]any{"status": tc.applyStatus, "msg": "route missing"})
				case "/invoice/pay":
					invoicePayHits.Add(1)
					var body map[string]any
					json.NewDecoder(r.Body).Decode(&body)
					if body["invoice_id"] != "88" || body["gateway"] != "credit" {
						t.Errorf("unexpected /invoice/pay body: %+v", body)
					}
					json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key"})
			_, err := c.legacyPay(context.Background(), "88")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			gotFallback := invoicePayHits.Load() > 0
			if gotFallback != tc.wantFallback {
				t.Fatalf("fallback=%v want=%v", gotFallback, tc.wantFallback)
			}
		})
	}
}
