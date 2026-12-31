package mofangfinance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProductStocksQueriesImportedOnly(t *testing.T) {
	var catalogHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/cart/all", "/cart/index":
			catalogHits++
			json.NewEncoder(w).Encode(map[string]any{"status": 200})
		case "/cart/get_product_config":
			pid := r.URL.Query().Get("pid")
			switch pid {
			case "9":
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{
					"id": 9, "stock_control": 1, "qty": 0,
					"cycle": []any{map[string]any{"billingcycle": "monthly", "product_price": "12.00", "setup_fee": "0"}},
				}}})
			case "8":
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{
					"id": 8, "hidden": 1, "stock_control": 1, "qty": 4,
				}}})
			default:
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": "商品不存在"})
			}
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key"})
	offers, err := c.ProductStocks(context.Background(), []string{"9", "8", "7"})
	if err != nil {
		t.Fatal(err)
	}
	if catalogHits != 0 {
		t.Fatalf("catalog hits %d", catalogHits)
	}
	if len(offers) != 3 || offers[0].Stock != 0 || !offers[0].Found || offers[0].Prices["monthly"] != 1200 {
		t.Fatalf("zero %+v", offers[0])
	}
	if !offers[1].Hidden || !offers[1].Found {
		t.Fatalf("hidden %+v", offers[1])
	}
	if offers[2].Found || offers[2].Error != "" {
		t.Fatalf("removed %+v", offers[2])
	}
}
