package mofangfinance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCatalogKeepsUpstreamGroupNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/login_api":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/v1/products":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"first_group": []any{
				map[string]any{"id": 1, "name": "云服务器", "group": []any{
					map[string]any{"id": 11, "name": "香港CN2", "product": []any{
						map[string]any{"id": 101, "name": "入门", "type": "cloud"},
					}},
					map[string]any{"id": 12, "name": "日本东京", "product": []any{
						map[string]any{"id": 102, "name": "标准", "type": "cloud"},
					}},
				}},
				map[string]any{"id": 2, "name": "独立服务器", "group": []any{
					map[string]any{"id": 21, "name": "E5", "product": []any{
						map[string]any{"id": 201, "name": "独服", "type": "dcim"},
					}},
				}},
			}}})
		case "/v1/productsconfig":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{}}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key", Options: map[string]string{"api_style": "v1"}})
	products, err := c.Products(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range products {
		got[p.ID] = p.GroupName
	}
	want := map[string]string{
		"101": "云服务器 / 香港CN2",
		"102": "云服务器 / 日本东京",
		"201": "独立服务器 / E5",
	}
	for id, name := range want {
		if got[id] != name {
			t.Fatalf("product %s group %q, catalog has %q", id, got[id], name)
		}
	}
}

func TestLegacyCatalogKeepsCartGroupNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/cart/all":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": []any{
				map[string]any{"id": 10, "name": "香港CN2", "products": []any{}},
				map[string]any{"id": 20, "name": "日本东京", "products": []any{}},
			}}})
		case "/cart/index":
			gid := r.URL.Query().Get("gid")
			name := map[string]string{"10": "香港入门", "20": "东京入门"}[gid]
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "products": []any{
				map[string]any{"id": gid + "1", "name": name, "billingcycle": "monthly", "product_price": "10.00"},
			}})
		case "/cart/get_product_config":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{}}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key"})
	products, err := c.Products(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range products {
		got[p.Name] = p.GroupName
	}
	if got["香港入门"] != "香港CN2" || got["东京入门"] != "日本东京" {
		t.Fatalf("groups %+v", got)
	}
}
