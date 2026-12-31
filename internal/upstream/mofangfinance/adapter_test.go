package mofangfinance

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

func fixture(t *testing.T, secret string, handler http.HandlerFunc) *Adapter {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(func(context.Context, string) (mofang.Account, error) {
		return mofang.Account{Config: mofang.Config{Username: "演示"}, Endpoint: platform.EndpointPolicy{ID: "test", BaseURL: srv.URL, Status: "enabled", AllowLocal: true}, Credentials: mofang.Credentials{APISecret: secret}}, nil
	}, &platform.OutboundProxy{Environment: "demo"})
}

func TestFinance(t *testing.T) {
	ctx := t.Context()
	secret, token := rand.Text(), rand.Text()
	var logins, pays atomic.Int32
	var interrupted atomic.Bool
	a := fixture(t, secret, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if r.Method == "POST" {
			if json.NewDecoder(r.Body).Decode(&b) != nil {
				t.Error("expected JSON")
			}
		}
		if r.URL.Path == "/zjmf_api_login" {
			if b["username"] != "演示" || b["password"] != secret || r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/" {
				t.Error("login protocol")
			}
			logins.Add(1)
			fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
			return
		}
		if r.Header.Get("Authorization") != "JWT "+token {
			t.Error("missing authorization")
		}
		if logins.Load() == 1 {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/cart/all":
			fmt.Fprint(w, `{"status":200,"data":{"products":[{"id":1,"name":"计算","products":[{"id":4}]},{"id":"2","name":"存储","products":[]}]}}`)
		case "/cart/index":
			if r.URL.Query().Get("gid") == "1" {
				fmt.Fprint(w, `{"status":200,"products":[{"id":4,"name":"实例","description":"<b>处理器：2核</b><p>内存：4GB 磁盘 80GB 带宽：10Mbps 独立IP 1 地区：北区</p>","stock_control":0,"qty":0,"billingcycle":"monthly","product_price":"1.23"}]}`)
			} else {
				fmt.Fprint(w, `{"status":200,"data":{"products":[{"id":5,"name":"有限","stock_control":1,"qty":"3","billingcycle":"yearly","sale_price":4.56},{"id":6,"name":"隐藏","hidden":1,"monthly":"2"},{"id":7,"name":"缺价","monthly":"-1"}]}}`)
			}
		case "/cart/get_product_config":
			if r.URL.Query().Get("pid") != "4" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"product_pricings":[{"billingcycle":"quarterly","price":"3.40"},{"annually":"5.67"}],"config_groups":[{"options":[{"name":"操作系统","sub":[{"name":"示例系统"}]}]}]}}`)
		case "/cart/add_to_shop":
			if b["pid"] != "4" || b["billingcycle"] != "monthly" || b["configoption"] == nil || b["checkout"] != float64(1) {
				t.Error("cart fields")
			}
			fmt.Fprint(w, `{"status":200,"data":{"pos":0}}`)
		case "/cart/settle":
			if b["pos"] != float64(0) || b["checkout"] != float64(1) {
				t.Error("settlement fields")
			}
			if interrupted.Load() {
				w.WriteHeader(502)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":13}}`)
		case "/invoice/pay":
			if b["invoice_id"] != "13" || b["gateway"] != "credit" {
				t.Error("payment fields")
			}
			pays.Add(1)
			fmt.Fprint(w, `{"status":200}`)
		case "/host/list":
			fmt.Fprint(w, `{"status":200,"data":{"list":[{"invoice_id":12,"id":1},{"invoice_id":13,"id":9}]}}`)
		case "/host/details":
			if r.URL.Query().Get("host_id") != "9" {
				t.Error("wrong host")
			}
			fmt.Fprint(w, `{"status":200,"data":{"host_data":{"domainstatus":"Active","nextduedate":"2000000000"}}}`)
		case "/host/renew":
			if b["hostid"] != "9" || b["billingcycles"] != "annually" || b["billingcycle"] != nil {
				t.Error("renew fields")
			}
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":13}}`)
		case "/provision/default":
			if b["id"] != "9" || b["is_api"] != float64(1) || b["func"] != "on" && (b["func"] != "reinstall" || b["os_id"] != "8") {
				t.Error("control fields")
			}
			fmt.Fprint(w, `{"status":200}`)
		default:
			t.Error("unexpected request")
			http.NotFound(w, r)
		}
	})
	items, err := a.ListCatalog(ctx, upstream.AccountRef{AccountID: "a"})
	if err != nil || len(items) != 4 {
		t.Fatalf("listing: %v, count %d", err, len(items))
	}
	p := items[0]
	if p.Group != "计算" || p.Costs["month"] != "123" || p.Costs["quarter"] != "340" || p.Costs["year"] != "567" || p.Stock != -1 || !p.Available || len(p.Systems) != 1 || strings.Contains(p.Description, "<") || p.CPU != 2 || p.MemoryMB != 4096 || p.DiskGB != 80 || p.IPCount != 1 || p.Region != "北区" || p.BandwidthMbps != 10 {
		t.Errorf("item: %+v", p)
	}
	if items[1].Costs["year"] != "456" || items[1].Stock != 3 || items[2].Available || items[3].Available {
		t.Error("availability")
	}
	ref := upstream.InstanceRef{AccountID: "a", RemoteID: "9"}
	provision := upstream.ProvisionRequest{AccountID: "a", RemoteSKU: "4", Cycle: "month"}
	res, err := a.Provision(ctx, provision)
	if upstream.NormalizeResult("provision", res, err, nil).Outcome != upstream.OutcomeSucceeded || res.RemoteID != "9" {
		t.Fatal("provision")
	}
	snap, err := a.SyncStatus(ctx, ref)
	if err != nil || snap.Status != "active" || snap.ExpiresAt.Unix() != 2000000000 {
		t.Fatal("instance status")
	}
	prev := time.Unix(1900000000, 0)
	res, err = a.Renew(ctx, upstream.RenewRequest{Instance: ref, CycleUnit: "year", PreviousExpiresAt: prev})
	if upstream.NormalizeResult("renew", res, err, &prev).Outcome != upstream.OutcomeSucceeded || pays.Load() != 2 {
		t.Fatal("renew")
	}
	res, err = a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: "on"})
	if upstream.NormalizeResult("power", res, err, nil).Outcome != upstream.OutcomeSucceeded {
		t.Fatal("power")
	}
	res, err = a.Reinstall(ctx, upstream.ReinstallRequest{Instance: ref, OSID: "8"})
	if upstream.NormalizeResult("reinstall", res, err, nil).Outcome != upstream.OutcomeSucceeded || logins.Load() != 2 {
		t.Fatal("reinstall or auth cache")
	}
	interrupted.Store(true)
	res, _ = a.Provision(ctx, provision)
	if res.Outcome != upstream.OutcomeUnknown || pays.Load() != 2 {
		t.Fatal("uncertain settlement replayed")
	}
	caps, _ := a.Capabilities(ctx, upstream.AccountRef{})
	_, e1 := a.Suspend(ctx, upstream.SuspendRequest{})
	_, e2 := a.Resume(ctx, upstream.ResumeRequest{})
	_, e3 := a.Terminate(ctx, upstream.TerminateRequest{})
	_, e4 := a.LookupOperation(ctx, upstream.OperationRef{})
	if caps.Terminate || caps.Suspend || caps.Resume || caps.AsyncQuery || !caps.Power || !caps.Reinstall {
		t.Fatal("capabilities")
	}
	for _, e := range []error{e1, e2, e3, e4} {
		if !errors.Is(e, upstream.ErrUnsupported) || upstream.NormalizeResult("", res, e, nil).ErrorCode != upstream.ErrNotSupported {
			t.Error("unsupported operation")
		}
	}
}

func TestAutoV1(t *testing.T) {
	secret, token := rand.Text(), rand.Text()
	a := fixture(t, secret, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zjmf_api_login":
			http.NotFound(w, r)
		case "/v1/login_api":
			if r.PostFormValue("account") != "演示" || r.PostFormValue("password") != secret {
				t.Error("expected form")
			}
			fmt.Fprintf(w, `{"data":{"jwt":%q}}`, token)
		case "/v1/products":
			fmt.Fprint(w, `{"data":{"products":[{"id":1,"name":"分组","products":[{"id":2,"name":"商品","price":{"monthly":"1.01"}}]}]}}`)
		default:
			t.Error("wrong route")
		}
	})
	items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "b"})
	if err != nil || len(items) != 1 || items[0].Costs["month"] != "101" {
		t.Fatal("v1 fallback")
	}
}

func TestLargeCatalog(t *testing.T) {
	var active, peak atomic.Int32
	token := rand.Text()
	a := fixture(t, rand.Text(), func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); p < n; p = peak.Load() {
			if peak.CompareAndSwap(p, n) {
				break
			}
		}
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprintf(w, `{"jwt":%q}`, token)
		case "/cart/all":
			var groups []map[string]any
			for i := range 65 {
				groups = append(groups, map[string]any{"id": i + 1, "name": "分组"})
			}
			json.NewEncoder(w).Encode(map[string]any{"first_group": []any{map[string]any{"second": groups}}})
		case "/cart/index":
			time.Sleep(time.Millisecond)
			gid := r.URL.Query().Get("gid")
			var rows []map[string]any
			for i := range 7 {
				rows = append(rows, map[string]any{"id": fmt.Sprint(gid, i), "name": "商品", "billingcycle": "monthly", "sale_price": "1.01"})
			}
			json.NewEncoder(w).Encode(map[string]any{"products": rows})
		case "/cart/get_product_config":
			fmt.Fprint(w, `{"data":{"product_pricings":{"quarterly":"2.35","annually":"4.56"}}}`)
		default:
			http.NotFound(w, r)
		}
	})
	items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "large"})
	if err != nil || len(items) != 455 || len(items[454].Costs) != 3 || peak.Load() > 5 || peak.Load() < 2 {
		t.Fatalf("count=%d concurrency=%d err=%v", len(items), peak.Load(), err)
	}
}
