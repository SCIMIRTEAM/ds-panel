package mofangfinance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

func catalogFixture(t *testing.T, cfg mofang.Config, secret string, handler http.HandlerFunc) (*Adapter, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	if cfg.Username == "" {
		cfg.Username = "演示"
	}
	a := New(func(context.Context, string) (mofang.Account, error) {
		return mofang.Account{Config: cfg, Endpoint: platform.EndpointPolicy{ID: "test", BaseURL: srv.URL, Status: "enabled", AllowLocal: true}, Credentials: mofang.Credentials{APISecret: secret}}, nil
	}, &platform.OutboundProxy{Environment: "demo"})
	return a, srv.URL
}

func TestEmptyGroupVariants(t *testing.T) {
	token := "tok-empty-group"
	a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "secret", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
		case "/cart/all":
			fmt.Fprint(w, `{"status":200,"first_group":[{"id":1,"name":"空null"},{"id":2,"name":"空数组"},{"id":3,"name":"缺字段"},{"id":4,"name":"正常"}]}`)
		case "/cart/index":
			switch r.URL.Query().Get("gid") {
			case "1":
				fmt.Fprint(w, `{"status":200,"products":null}`)
			case "2":
				fmt.Fprint(w, `{"status":200,"data":{"products":[]}}`)
			case "3":
				fmt.Fprint(w, `{"status":200}`)
			case "4":
				fmt.Fprint(w, `{"status":200,"products":[{"id":41,"name":"可用主机","billingcycle":"monthly","product_price":"10.00"}]}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	})
	items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "empty-variants"})
	if err != nil || len(items) != 1 || items[0].RemoteSKU != "41" || items[0].Group != "正常" {
		t.Fatalf("items=%+v err=%v", items, err)
	}

	t.Run("wrong type fails whole catalog", func(t *testing.T) {
		b, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "secret", func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/zjmf_api_login":
				fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
			case "/cart/all":
				fmt.Fprint(w, `{"status":200,"products":[{"id":1,"name":"一"},{"id":2,"name":"二"}]}`)
			case "/cart/index":
				if r.URL.Query().Get("gid") == "2" {
					fmt.Fprint(w, `{"status":200,"products":"bad-type"}`)
					return
				}
				fmt.Fprint(w, `{"status":200,"products":[{"id":11,"name":"商品"}]}`)
			default:
				http.NotFound(w, r)
			}
		})
		items, err := b.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "wrong-type"})
		var ce *upstream.CatalogError
		if err == nil || items != nil || !errors.As(err, &ce) || ce.Category != upstream.CatUpstreamUnrecognized {
			t.Fatalf("expected typed failure, items=%v err=%v", items, err)
		}
	})

	t.Run("one group http failure fails whole catalog", func(t *testing.T) {
		b, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "secret", func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/zjmf_api_login":
				fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
			case "/cart/all":
				fmt.Fprint(w, `{"status":200,"products":[{"id":1,"name":"一"},{"id":2,"name":"二"}]}`)
			case "/cart/index":
				if r.URL.Query().Get("gid") == "2" {
					w.WriteHeader(http.StatusInternalServerError)
					fmt.Fprint(w, `{"error":"upstream secret body"}`)
					return
				}
				fmt.Fprint(w, `{"status":200,"products":[{"id":11,"name":"商品"}]}`)
			default:
				http.NotFound(w, r)
			}
		})
		items, err := b.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "group-500"})
		if err == nil || items != nil || !strings.Contains(fmt.Sprint(err), upstream.CatUpstreamUnrecognized) {
			t.Fatalf("expected group failure to fail pull, items=%v err=%v", items, err)
		}
	})

	t.Run("top level null groups is empty catalog", func(t *testing.T) {
		b, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "secret", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/zjmf_api_login" {
				fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
				return
			}
			if r.URL.Path == "/cart/all" {
				fmt.Fprint(w, `{"status":200,"products":null}`)
				return
			}
			http.NotFound(w, r)
		})
		items, err := b.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "null-groups"})
		if err != nil || items == nil || len(items) != 0 {
			t.Fatalf("expected explicit empty catalog, items=%v err=%v", items, err)
		}
	})
}

func TestPrefixDiscoveryAndReuse(t *testing.T) {
	token := "prefix-jwt"
	t.Run("root legacy works without prefix", func(t *testing.T) {
		var prefixedHits atomic.Int32
		a, _ := catalogFixture(t, mofang.Config{APIMode: "auto"}, "sec", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/apimanage") {
				prefixedHits.Add(1)
			}
			switch r.URL.Path {
			case "/zjmf_api_login":
				fmt.Fprintf(w, `{"status":"200","jwt":%q}`, token)
			case "/cart/all":
				fmt.Fprint(w, `{"status":"200","products":[{"id":1,"name":"根"}]}`)
			case "/cart/index":
				fmt.Fprint(w, `{"status":"success","products":[{"id":11,"name":"根商品","price":{"monthly":"2.00"}}]}`)
			default:
				http.NotFound(w, r)
			}
		})
		ov, err := a.TestCatalog(t.Context(), upstream.AccountRef{AccountID: "root-ok"})
		if err != nil || ov.Groups != 1 || ov.Products != 1 || prefixedHits.Load() != 0 {
			t.Fatalf("ov=%+v prefixed=%d err=%v", ov, prefixedHits.Load(), err)
		}
	})

	for _, missMode := range []string{"http404", "html"} {
		t.Run("discovers apimanage after root "+missMode, func(t *testing.T) {
			var rootCart, prefixedCart atomic.Int32
			a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "sec", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/zjmf_api_login":
					if missMode == "html" {
						w.Header().Set("Content-Type", "text/html; charset=utf-8")
						fmt.Fprint(w, `<!DOCTYPE html><html><head><title>portal</title></head><body>login</body></html>`)
					} else {
						http.NotFound(w, r)
					}
				case "/apimanage/zjmf_api_login":
					fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
				case "/apimanage/cart/all":
					prefixedCart.Add(1)
					fmt.Fprint(w, `{"status":200,"products":[{"id":1,"name":"前缀组"}]}`)
				case "/apimanage/cart/index":
					prefixedCart.Add(1)
					fmt.Fprint(w, `{"status":200,"products":[{"id":12,"name":"前缀商品","monthly":"5"}]}`)
				case "/cart/all", "/cart/index":
					rootCart.Add(1)
					http.NotFound(w, r)
				default:
					http.NotFound(w, r)
				}
			})
			ctx := t.Context()
			ref := upstream.AccountRef{AccountID: "prefixed-acct"}
			for range 2 {
				items, err := a.ListCatalog(ctx, ref)
				if err != nil || len(items) != 1 || items[0].RemoteSKU != "12" {
					t.Fatalf("items=%+v err=%v", items, err)
				}
			}
			if rootCart.Load() != 0 || prefixedCart.Load() != 4 {
				t.Fatalf("rootCart=%d prefixedCart=%d", rootCart.Load(), prefixedCart.Load())
			}
		})
	}

	t.Run("base url with prefix used directly", func(t *testing.T) {
		var rootHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/apimanage/") {
				rootHits.Add(1)
				http.NotFound(w, r)
				return
			}
			switch r.URL.Path {
			case "/apimanage/zjmf_api_login":
				fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
			case "/apimanage/cart/all":
				fmt.Fprint(w, `{"status":200,"products":[{"id":1,"name":"已有前缀"}]}`)
			case "/apimanage/cart/index":
				fmt.Fprint(w, `{"status":200,"products":[{"id":13,"name":"商品","monthly":"3"}]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		a := New(func(context.Context, string) (mofang.Account, error) {
			return mofang.Account{Config: mofang.Config{Username: "u", APIMode: "auto"}, Endpoint: platform.EndpointPolicy{ID: "test", BaseURL: srv.URL + "/apimanage", Status: "enabled", AllowLocal: true}, Credentials: mofang.Credentials{APISecret: "s"}}, nil
		}, &platform.OutboundProxy{Environment: "demo"})
		items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "base-has-prefix"})
		if err != nil || len(items) != 1 || rootHits.Load() != 0 {
			t.Fatalf("items=%+v rootHits=%d err=%v", items, rootHits.Load(), err)
		}
	})
}

func TestAutoV1FallbackOnHTTP404AndHTML(t *testing.T) {
	for _, miss := range []string{"http404", "html"} {
		t.Run(miss, func(t *testing.T) {
			var v1GroupCalls atomic.Int32
			a, _ := catalogFixture(t, mofang.Config{APIMode: "auto"}, "sec", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/zjmf_api_login", "/apimanage/zjmf_api_login":
					if miss == "html" {
						w.Header().Set("Content-Type", "text/html")
						fmt.Fprint(w, `<html><body>not api</body></html>`)
						return
					}
					http.NotFound(w, r)
				case "/v1/login_api":
					if r.PostFormValue("password") != "sec" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					fmt.Fprint(w, `{"data":{"jwt":"v1tok"}}`)
				case "/v1/products":
					fmt.Fprint(w, `{"status":"success","data":{"products":[{"id":1,"name":"V1组","products":[{"id":21,"name":"V1商品","price":{"monthly":"1.01"}}]}]}}`)
				default:
					if strings.HasPrefix(r.URL.Path, "/cart/") {
						v1GroupCalls.Add(1)
					}
					http.NotFound(w, r)
				}
			})
			items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "auto-v1-" + miss})
			if err != nil || len(items) != 1 || items[0].RemoteSKU != "21" || v1GroupCalls.Load() != 0 {
				t.Fatalf("items=%+v legacyCartCalls=%d err=%v", items, v1GroupCalls.Load(), err)
			}
		})
	}
}

func TestCatalogLargeOverOneMegabyte(t *testing.T) {
	var configCalls atomic.Int32
	a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "big-secret", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprint(w, `{"status":200,"jwt":"big-jwt"}`)
		case "/cart/all":
			groups := make([]map[string]any, 0, 67)
			pad := strings.Repeat("x", 20000)
			for i := 1; i <= 67; i++ {
				groups = append(groups, map[string]any{"id": i, "name": fmt.Sprintf("分组%d", i), "note": pad})
			}
			raw, _ := json.Marshal(map[string]any{"status": 200, "products": groups})
			if len(raw) < (1 << 20) {
				t.Errorf("fixture cart/all only %d bytes", len(raw))
			}
			w.Write(raw)
		case "/cart/index":
			gid := 0
			fmt.Sscan(r.URL.Query().Get("gid"), &gid)
			rows := make([]map[string]any, 0, 6)
			if gid%10 != 0 {
				for j := range 6 {
					rows = append(rows, map[string]any{"id": fmt.Sprint(gid*100 + j), "name": fmt.Sprintf("商品%d", gid*100+j), "monthly": "12.34"})
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "products": rows})
		case "/cart/get_product_config":
			configCalls.Add(1)
			fmt.Fprint(w, `{"status":200,"data":{}}`)
		default:
			http.NotFound(w, r)
		}
	})
	// Default proxy response cap is 256 KiB; catalog requests must still read ~1.3 MB.
	items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "big-catalog"})
	if err != nil || len(items) != 61*6 {
		t.Fatalf("len=%d want=%d err=%v", len(items), 61*6, err)
	}
	beforeCfg := configCalls.Load()
	ov, err := a.TestCatalog(t.Context(), upstream.AccountRef{AccountID: "big-catalog-test"})
	if err != nil || ov.Groups != 67 || ov.Products != 61*6 {
		t.Fatalf("overview=%+v err=%v", ov, err)
	}
	if after := configCalls.Load(); after != beforeCfg {
		t.Fatalf("TestCatalog must not fetch per-product config, delta=%d", after-beforeCfg)
	}
}

func TestSlowGroupsAndTimeoutClassification(t *testing.T) {
	t.Run("slow groups complete within budget", func(t *testing.T) {
		var active, peak atomic.Int32
		a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "sec", func(w http.ResponseWriter, r *http.Request) {
			cur := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); cur > old && !peak.CompareAndSwap(old, cur); old = peak.Load() {
			}
			switch r.URL.Path {
			case "/zjmf_api_login":
				fmt.Fprint(w, `{"status":200,"jwt":"t"}`)
			case "/cart/all":
				rows := make([]map[string]any, 0, 20)
				for i := 1; i <= 20; i++ {
					rows = append(rows, map[string]any{"id": i, "name": "组"})
				}
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "products": rows})
			case "/cart/index":
				time.Sleep(120 * time.Millisecond)
				fmt.Fprint(w, `{"status":200,"products":[{"id":9,"name":"慢商品","monthly":"9"}]}`)
			default:
				http.NotFound(w, r)
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		items, err := a.ListCatalog(ctx, upstream.AccountRef{AccountID: "slow-ok"})
		if err != nil || peak.Load() > 5 || peak.Load() < 2 {
			t.Fatalf("slow groups failed or unbounded: peak=%d err=%v", peak.Load(), err)
		}
		_ = items // items deduplicate remote SKU 9 across groups; only latency and bounds matter.
	})

	t.Run("slow group timeout reports timeout", func(t *testing.T) {
		a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "sec", func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/zjmf_api_login":
				fmt.Fprint(w, `{"status":200,"jwt":"t"}`)
			case "/cart/all":
				fmt.Fprint(w, `{"status":200,"products":[{"id":1,"name":"组"}]}`)
			case "/cart/index":
				select {
				case <-time.After(3 * time.Second):
					fmt.Fprint(w, `{"status":200,"products":[]}`)
				case <-r.Context().Done():
				}
			default:
				http.NotFound(w, r)
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		_, err := a.ListCatalog(ctx, upstream.AccountRef{AccountID: "slow-timeout"})
		var ce *upstream.CatalogError
		if !errors.As(err, &ce) || ce.Category != upstream.CatTimeout || upstream.CatalogFailureMessage(ce.Category) != "请求超时" {
			t.Fatalf("expected timeout category, got %T %v", err, err)
		}
	})

	t.Run("login timeout reports timeout at login stage", func(t *testing.T) {
		a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "sec", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/zjmf_api_login" {
				select {
				case <-time.After(2 * time.Second):
					fmt.Fprint(w, `{"status":200,"jwt":"t"}`)
				case <-r.Context().Done():
				}
				return
			}
			http.NotFound(w, r)
		})
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		_, err := a.ListCatalog(ctx, upstream.AccountRef{AccountID: "login-timeout"})
		var ce *upstream.CatalogError
		if !errors.As(err, &ce) || ce.Category != upstream.CatTimeout || ce.Stage != upstream.StageLogin {
			t.Fatalf("expected login timeout, got %v", err)
		}
	})

	t.Run("oversized response reports response too large", func(t *testing.T) {
		a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "sec", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/zjmf_api_login" {
				fmt.Fprint(w, `{"status":200,"jwt":"t"}`)
				return
			}
			if r.URL.Path == "/cart/all" {
				w.Write([]byte(`{"status":200,"padding":"` + strings.Repeat("x", (4<<20)+1024) + `"}`))
				return
			}
			http.NotFound(w, r)
		})
		_, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "too-big"})
		var ce *upstream.CatalogError
		if !errors.As(err, &ce) || ce.Category != upstream.CatResponseTooLarge || upstream.CatalogFailureMessage(ce.Category) != "响应过大" {
			t.Fatalf("expected response_too_large, got %v", err)
		}
	})
}

func TestStatusVariantsAndTestOverview(t *testing.T) {
	for _, st := range []string{"200", `"200"`, `"success"`} {
		t.Run("status "+st, func(t *testing.T) {
			a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "sec", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/zjmf_api_login":
					fmt.Fprintf(w, `{"status":%s,"jwt":"tok"}`, st)
				case "/cart/all":
					fmt.Fprintf(w, `{"status":%s,"first_group":[{"id":1,"name":"A"},{"id":2,"name":"B"}]}`, st)
				case "/cart/index":
					if r.URL.Query().Get("gid") == "1" {
						fmt.Fprintf(w, `{"status":%s,"products":[{"id":101,"name":"P1","monthly":"1"}]}`, st)
					} else {
						fmt.Fprintf(w, `{"status":%s,"products":null}`, st)
					}
				default:
					http.NotFound(w, r)
				}
			})
			ov, err := a.TestCatalog(t.Context(), upstream.AccountRef{AccountID: "ov-" + st})
			if err != nil || ov.Groups != 2 || ov.Products != 1 {
				t.Fatalf("ov=%+v err=%v", ov, err)
			}
		})
	}
}

func TestCatalogEnrichesPartialPricingAndSkipsCompleteOrHidden(t *testing.T) {
	var hits sync.Map
	var activeCfg, peakCfg atomic.Int32
	a, _ := catalogFixture(t, mofang.Config{APIMode: "legacy"}, "sec", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprint(w, `{"status":200,"jwt":"cfg-skip"}`)
		case "/cart/all":
			fmt.Fprint(w, `{"status":200,"first_group":[{"id":1,"name":"组"}]}`)
		case "/cart/index":
			rows := []map[string]any{
				{"id": 100, "name": "仅月付", "monthly": "10.00"},
				{"id": 101, "name": "月付年付", "price": map[string]any{"monthly": "5", "yearly": "50"}},
				{"id": 300, "name": "配置齐全", "cpu": 2, "price": map[string]any{"monthly": "10", "quarterly": "30", "yearly": "100"}, "config_groups": []any{map[string]any{"options": []any{map[string]any{"name": "操作系统", "sub": []any{map[string]any{"name": "示例系统"}}}}}}},
				{"id": 301, "name": "隐藏商品", "monthly": "5", "hidden": 1},
			}
			for i := range 10 {
				rows = append(rows, map[string]any{"id": fmt.Sprint(200 + i), "name": "缺价商品"})
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "products": rows})
		case "/cart/get_product_config":
			pid := r.URL.Query().Get("pid")
			v, _ := hits.LoadOrStore(pid, new(atomic.Int32))
			v.(*atomic.Int32).Add(1)
			cur := activeCfg.Add(1)
			defer activeCfg.Add(-1)
			for old := peakCfg.Load(); cur > old && !peakCfg.CompareAndSwap(old, cur); old = peakCfg.Load() {
			}
			time.Sleep(15 * time.Millisecond)
			fmt.Fprint(w, `{"status":200,"data":{"product_pricings":{"monthly":"20.00","quarterly":"30.00"}}}`)
		default:
			http.NotFound(w, r)
		}
	})
	items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "priced-skip"})
	if err != nil || len(items) != 14 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
	byID := map[string]upstream.CatalogItem{}
	for _, item := range items {
		byID[item.RemoteSKU] = item
	}
	if byID["100"].Costs["month"] != "2000" || byID["100"].Costs["quarter"] != "3000" || byID["101"].Costs["year"] != "5000" {
		t.Fatalf("config prices not merged: %+v %+v", byID["100"], byID["101"])
	}
	if byID["200"].Costs["month"] != "2000" {
		t.Fatalf("missing-price product not enriched: %+v", byID["200"])
	}
	for _, id := range []string{"300", "301"} {
		v, ok := hits.Load(id)
		if ok && v.(*atomic.Int32).Load() > 0 {
			t.Fatalf("complete or hidden product %s triggered config request", id)
		}
	}
	for _, id := range []string{"100", "101"} {
		v, ok := hits.Load(id)
		if !ok || v.(*atomic.Int32).Load() == 0 {
			t.Fatalf("partially priced product %s was not enriched", id)
		}
	}
	for i := range 10 {
		id := fmt.Sprint(200 + i)
		v, ok := hits.Load(id)
		if !ok || v.(*atomic.Int32).Load() == 0 {
			t.Fatalf("missing-price product %s was not enriched", id)
		}
	}
	if peak := peakCfg.Load(); peak > 5 || peak < 2 {
		t.Fatalf("config enrichment concurrency peak=%d, want bounded 2..5", peak)
	}
}
