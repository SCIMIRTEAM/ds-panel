package mofangfinance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPullBoundedAndPartial(t *testing.T) {
	var inflight int32
	var maxIn int32
	var logins int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		cur := atomic.AddInt32(&inflight, 1)
		for {
			old := atomic.LoadInt32(&maxIn)
			if cur <= old || atomic.CompareAndSwapInt32(&maxIn, old, cur) {
				break
			}
		}
		defer atomic.AddInt32(&inflight, -1)
		switch r.URL.Path {
		case "/zjmf_api_login":
			atomic.AddInt32(&logins, 1)
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/cart/all":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": []any{
				map[string]any{"id": 1, "name": "限时抢购", "products": []any{}},
				map[string]any{"id": 2, "name": "坏分组", "products": []any{}},
			}}})
		case "/cart/index":
			if r.URL.Query().Get("gid") == "2" {
				w.WriteHeader(500)
				json.NewEncoder(w).Encode(map[string]any{"status": 500, "msg": "分组不可用"})
				return
			}
			products := []any{}
			for i := 1; i <= 16; i++ {
				products = append(products, map[string]any{
					"id": i, "name": "香港 2H2G-2M (折扣)", "billingcycle": "月付", "product_price": "9.90",
					"description": "硬盘:30GSSD\n内存：2G\n宽带：2M\n处理器：2核",
				})
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "products": products})
		case "/cart/get_product_config":
			time.Sleep(40 * time.Millisecond)
			if r.URL.Query().Get("pid") == "3" {
				w.WriteHeader(500)
				json.NewEncoder(w).Encode(map[string]any{"status": 500, "msg": "配置失败"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{
				"configoptions": []any{map[string]any{"id": 1, "option_name": "CPU", "option_type": 6, "sub": []any{map[string]any{"id": 1, "option_name": "2核"}}}},
			}}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key"})
	start := time.Now()
	products, err := c.Products(context.Background())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(products) != 16 {
		t.Fatalf("products %d", len(products))
	}
	if atomic.LoadInt32(&maxIn) > pullWorkers {
		t.Fatalf("inflight %d", maxIn)
	}
	if atomic.LoadInt32(&maxIn) < 4 {
		t.Fatalf("expected overlap, inflight %d", maxIn)
	}
	if elapsed > 450*time.Millisecond {
		t.Fatalf("pull took %s", elapsed)
	}
	var failed *Product
	for i := range products {
		if products[i].ID == "3" {
			failed = &products[i]
		}
		if products[i].Prices["monthly"] != 990 || products[i].CPU != 2 || products[i].MemoryMB != 2048 || products[i].DiskGB != 30 {
			t.Fatalf("product %+v", products[i])
		}
	}
	if failed == nil {
		t.Fatal("missing failed product")
	}
	warns := c.Warnings()
	if len(warns) < 2 {
		t.Fatalf("warnings %#v", warns)
	}
	if atomic.LoadInt32(&logins) != 1 {
		t.Fatalf("logins %d", logins)
	}
}

func TestLoginSingleFlight(t *testing.T) {
	var logins int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/zjmf_api_login" {
			atomic.AddInt32(&logins, 1)
			time.Sleep(30 * time.Millisecond)
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"credit": "1.00", "username": "a"}})
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key"})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Account(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if atomic.LoadInt32(&logins) != 1 {
		t.Fatalf("logins %d", logins)
	}
}
