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
	"sync"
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
			if fmt.Sprint(b["pos"]) != "[0]" || b["checkout"] != float64(1) {
				t.Error("settlement fields")
			}
			if interrupted.Load() {
				w.WriteHeader(502)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":13}}`)
		case "/apply_credit":
			if b["invoiceid"] != float64(13) || b["enough"] != float64(1) || b["use_credit"] != float64(1) {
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
			if b["id"] != "9" || b["is_api"] != float64(1) || b["func"] != "on" && (b["func"] != "reinstall" || b["os"] != "8" || b["port"] != float64(22) || b["os_id"] != nil) {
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
			http.NotFound(w, r)
		}
	})
	items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "b"})
	if err != nil || len(items) != 1 || items[0].Costs["month"] != "101" {
		t.Fatal("v1 fallback")
	}
}

func TestLargeCatalog(t *testing.T) {
	var active, peak, configCalls atomic.Int32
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
			configCalls.Add(1)
			fmt.Fprint(w, `{"data":{"product_pricings":{"quarterly":"2.35","annually":"4.56"}}}`)
		default:
			http.NotFound(w, r)
		}
	})
	items, err := a.ListCatalog(t.Context(), upstream.AccountRef{AccountID: "large"})
	if err != nil || len(items) != 455 || items[454].Costs["month"] != "101" || len(items[454].Costs) != 3 || configCalls.Load() != 455 || peak.Load() > 5 || peak.Load() < 2 {
		t.Fatalf("count=%d concurrency=%d err=%v", len(items), peak.Load(), err)
	}
}

func TestSingleflightAuthStatusAndOriginHeaders(t *testing.T) {
	ctx := t.Context()
	secret, token := rand.Text(), rand.Text()
	var logins, reads, writes atomic.Int32
	var forceAuthFail atomic.Int32 // 0=ok, 1=http401 once, 2=business401 always, 3=http401 always
	a := fixture(t, secret, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/" {
			t.Errorf("missing Origin/Referer on %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Path == "/zjmf_api_login" {
			time.Sleep(15 * time.Millisecond)
			n := logins.Add(1)
			fmt.Fprintf(w, `{"status":"success","jwt":"%s-%d"}`, token, n)
			return
		}
		switch forceAuthFail.Load() {
		case 1:
			if forceAuthFail.CompareAndSwap(1, 0) {
				w.WriteHeader(401)
				return
			}
		case 2:
			fmt.Fprint(w, `{"status":401}`)
			return
		case 3:
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/host/details":
			reads.Add(1)
			status := `"200"`
			if reads.Load()%2 == 0 {
				status = `"success"`
			}
			fmt.Fprintf(w, `{"status":%s,"data":{"host_data":{"domainstatus":"Active","nextduedate":"2000000000"}}}`, status)
		case "/provision/default":
			writes.Add(1)
			fmt.Fprint(w, `{"status":"success"}`)
		default:
			http.NotFound(w, r)
		}
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			snap, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"})
			if err != nil || snap.Status != upstream.StatusActive {
				t.Errorf("concurrent SyncStatus: %v %+v", err, snap)
			}
		})
	}
	wg.Wait()
	if logins.Load() != 1 {
		t.Fatalf("concurrent login ran %d times, want 1", logins.Load())
	}
	// Single HTTP 401 refreshes once and retries once.
	forceAuthFail.Store(1)
	if snap, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}); err != nil || snap.Status != upstream.StatusActive {
		t.Fatalf("401 single retry failed: %v %+v", err, snap)
	}
	if logins.Load() != 2 {
		t.Fatalf("expected 2 logins after one 401, got %d", logins.Load())
	}
	// Persistent HTTP 401 only retries once (1 re-login) and fails.
	forceAuthFail.Store(3)
	beforeLogins := logins.Load()
	if _, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}); err == nil {
		t.Fatal("expected auth failure on repeated 401")
	}
	if logins.Load()-beforeLogins != 1 {
		t.Fatalf("expected exactly 1 relogin on persistent 401, got %d", logins.Load()-beforeLogins)
	}
	// Business 401 on a write must NOT replay the write (protect against side effects).
	forceAuthFail.Store(0)
	if _, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}); err != nil {
		t.Fatal(err)
	}
	forceAuthFail.Store(2)
	beforeWrites := writes.Load()
	res, err := a.Power(ctx, upstream.PowerRequest{Instance: upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}, Action: "on"})
	if err != nil || res.Outcome != upstream.OutcomeUnknown || writes.Load() != beforeWrites {
		t.Fatalf("business 401 on write should be uncertain without replay: res=%+v err=%v writes=%d", res, err, writes.Load()-beforeWrites)
	}
}

func TestPaymentFallbackConditionsAndV1Fund(t *testing.T) {
	ctx := t.Context()
	secret, token := rand.Text(), rand.Text()

	runCase := func(name string, applyHandler func(w http.ResponseWriter, r *http.Request), wantFallback bool, wantOutcome upstream.Outcome) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			var applyCalls, legacyPayCalls atomic.Int32
			a := fixture(t, secret, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/" {
					t.Errorf("missing Origin/Referer on %s", r.URL.Path)
				}
				switch r.URL.Path {
				case "/zjmf_api_login":
					fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
				case "/cart/add_to_shop":
					fmt.Fprint(w, `{"status":200,"data":{"pos":[0]}}`)
				case "/cart/settle":
					fmt.Fprint(w, `{"status":200,"data":{"invoice_id":21}}`)
				case "/apply_credit":
					applyCalls.Add(1)
					applyHandler(w, r)
				case "/invoice/pay":
					legacyPayCalls.Add(1)
					var b map[string]any
					_ = json.NewDecoder(r.Body).Decode(&b)
					if b["invoice_id"] != "21" || b["gateway"] != "credit" {
						t.Errorf("unexpected fallback payload: %v", b)
					}
					fmt.Fprint(w, `{"status":200}`)
				case "/host/list":
					fmt.Fprint(w, `{"status":200,"data":{"list":[{"invoice_id":21,"id":99,"domainstatus":"Active","nextduedate":"2000000000"}]}}`)
				default:
					http.NotFound(w, r)
				}
			})
			res, err := a.Provision(ctx, upstream.ProvisionRequest{
				OperationHeader: upstream.OperationHeader{IdempotencyKey: "k-" + name},
				AccountID:       "pay", RemoteSKU: "4", Cycle: "month",
			})
			if err != nil || res.Outcome != wantOutcome {
				t.Fatalf("outcome=%s err=%v want=%s", res.Outcome, err, wantOutcome)
			}
			if applyCalls.Load() != 1 {
				t.Fatalf("applyCalls=%d want 1", applyCalls.Load())
			}
			gotFallback := legacyPayCalls.Load() > 0
			if gotFallback != wantFallback || legacyPayCalls.Load() > 1 {
				t.Fatalf("fallback=%v (calls=%d) want=%v", gotFallback, legacyPayCalls.Load(), wantFallback)
			}
		})
	}

	runCase("http404_fallback", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}, true, upstream.OutcomeSucceeded)
	runCase("http405_fallback", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}, true, upstream.OutcomeSucceeded)
	runCase("business404_no_fallback", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":404,"msg":"账单不存在"}`)
	}, false, upstream.OutcomePending)
	runCase("insufficient_balance_no_fallback", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":400,"msg":"余额不足"}`)
	}, false, upstream.OutcomePending)
	runCase("http500_no_fallback", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}, false, upstream.OutcomePending)
	runCase("html_page_no_fallback", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<!doctype html><html><body>Gateway Error</body></html>`)
	}, false, upstream.OutcomePending)
	runCase("unpaid_no_fallback", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":200,"data":{"invoice_status":"Unpaid"}}`)
	}, false, upstream.OutcomePending)
	runCase("disconnect_no_fallback", func(w http.ResponseWriter, r *http.Request) {
		if h, ok := w.(http.Hijacker); ok {
			if c, _, err := h.Hijack(); err == nil {
				c.Close()
				return
			}
		}
		w.WriteHeader(http.StatusBadGateway)
	}, false, upstream.OutcomePending)

	// V1 mode uses POST /v1/invoices/{id}/fund with form {id} and status 1001 or generic success for both provision and renew.
	var v1FundCalls atomic.Int32
	v1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/" {
			t.Errorf("missing Origin/Referer on v1 %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/v1/login_api":
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, token)
		case "/cart/add_to_shop":
			fmt.Fprint(w, `{"status":200,"data":{"pos":0}}`)
		case "/cart/settle":
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":55}}`)
		case "/v1/invoices/55/fund":
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || r.PostFormValue("id") != "55" {
				t.Errorf("bad v1 fund request: ct=%q id=%q", r.Header.Get("Content-Type"), r.PostFormValue("id"))
			}
			if v1FundCalls.Add(1) == 1 {
				fmt.Fprint(w, `{"status":1001,"msg":"付款成功"}`)
			} else {
				fmt.Fprint(w, `{"status":"success"}`)
			}
		case "/host/list":
			fmt.Fprint(w, `{"status":200,"data":{"list":[{"invoice_id":55,"id":77}]}}`)
		case "/host/details":
			due := "2000000000"
			if v1FundCalls.Load() >= 2 {
				due = "2100000000"
			}
			fmt.Fprintf(w, `{"status":200,"data":{"host_data":{"domainstatus":"Active","nextduedate":%q}}}`, due)
		case "/host/renew":
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":55}}`)
		default:
			t.Errorf("unexpected v1 path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer v1Srv.Close()
	v1Adapter := New(func(context.Context, string) (mofang.Account, error) {
		return mofang.Account{
			Config:      mofang.Config{Username: "演示", APIMode: "v1"},
			Endpoint:    platform.EndpointPolicy{ID: "v1", BaseURL: v1Srv.URL, Status: "enabled", AllowLocal: true},
			Credentials: mofang.Credentials{APISecret: secret},
		}, nil
	}, &platform.OutboundProxy{Environment: "demo"})
	res, err := v1Adapter.Provision(ctx, upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{IdempotencyKey: "v1-prov"},
		AccountID:       "v1", RemoteSKU: "4", Cycle: "month",
	})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || res.RemoteID != "77" {
		t.Fatalf("v1 provision failed: %+v %v", res, err)
	}
	prev := time.Unix(2000000000, 0)
	res, err = v1Adapter.Renew(ctx, upstream.RenewRequest{
		OperationHeader:   upstream.OperationHeader{IdempotencyKey: "v1-renew"},
		Instance:          upstream.InstanceRef{AccountID: "v1", RemoteID: "77"},
		CycleUnit:         "month",
		PreviousExpiresAt: prev,
	})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || res.ExpiresAt.Unix() != 2100000000 || v1FundCalls.Load() != 2 {
		t.Fatalf("v1 renew failed: %+v %v fundCalls=%d", res, err, v1FundCalls.Load())
	}
}

func TestCheckpointsRecoveryImageReinstallAndRedaction(t *testing.T) {
	ctx := t.Context()
	secret, token, rootPass := rand.Text(), rand.Text(), rand.Text()
	var addCalls, settleCalls, payCalls, renewCalls atomic.Int32
	var failStage atomic.Value
	failStage.Store("")
	var capturedHost, capturedSubOpt, capturedReinstallOS string

	a := fixture(t, secret, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if r.Method == "POST" {
			_ = json.NewDecoder(r.Body).Decode(&b)
		}
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
		case "/cart/add_to_shop":
			addCalls.Add(1)
			capturedHost, _ = b["host"].(string)
			if cfg, ok := b["configoption"].(map[string]any); ok {
				capturedSubOpt, _ = cfg["100"].(string)
			}
			switch failStage.Load().(string) {
			case "add_reject":
				fmt.Fprintf(w, `{"status":400,"msg":"%s %s"}`, secret, token)
				return
			case "add_html":
				fmt.Fprintf(w, `<html><body>%s %s</body></html>`, secret, token)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"pos":[0,2]}}`)
		case "/cart/settle":
			settleCalls.Add(1)
			if fmt.Sprint(b["pos"]) != "[0 2]" {
				t.Errorf("expected pos array [0 2], got %v", b["pos"])
			}
			if failStage.Load().(string) == "settle_reject" {
				fmt.Fprint(w, `{"status":400,"msg":"later reject"}`)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":88}}`)
		case "/apply_credit":
			payCalls.Add(1)
			if failStage.Load().(string) == "pay_html" {
				fmt.Fprintf(w, `<html>502 %s</html>`, secret)
				return
			}
			fmt.Fprint(w, `{"status":200}`)
		case "/host/list":
			if failStage.Load().(string) == "list_fail" {
				w.WriteHeader(502)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"list":[{"invoice_id":88,"id":44,"domainstatus":"Active","nextduedate":"2000000000"}]}}`)
		case "/host/renew":
			renewCalls.Add(1)
			if failStage.Load().(string) == "renew_drop" {
				w.WriteHeader(502)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":89}}`)
		case "/host/details":
			due := "2000000000"
			if failStage.Load().(string) == "renew_advanced" {
				due = "2100000000"
			}
			fmt.Fprintf(w, `{"status":200,"data":{"host_data":{"domainstatus":"Active","nextduedate":%q}}}`, due)
		case "/provision/default":
			capturedReinstallOS, _ = b["os"].(string)
			if b["port"] != float64(22) || b["is_api"] != float64(1) || b["func"] != "reinstall" {
				t.Errorf("bad reinstall payload: %v", b)
			}
			if failStage.Load().(string) == "reinstall_fail" {
				fmt.Fprintf(w, `{"status":400,"msg":"%s %s"}`, secret, rootPass)
				return
			}
			fmt.Fprint(w, `{"status":200}`)
		default:
			http.NotFound(w, r)
		}
	})

	// 1. Pre-write checkpoint save failure must stop immediately without sending any write.
	saveErrCtx := mofang.WithCheckpoint(ctx, mofang.Checkpoint{}, func(context.Context, mofang.Checkpoint) error {
		return errors.New("db write failed")
	})
	res, err := a.Provision(saveErrCtx, upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if err != nil || res.Outcome != upstream.OutcomeUnknown || addCalls.Load() != 0 {
		t.Fatalf("save failure must block write: res=%+v err=%v addCalls=%d", res, err, addCalls.Load())
	}

	// 2. First-step explicit rejection returns Rejected and does not leak secrets.
	failStage.Store("add_reject")
	var saved mofang.Checkpoint
	cpCtx := func() context.Context {
		return mofang.WithCheckpoint(ctx, saved, func(_ context.Context, next mofang.Checkpoint) error {
			saved = next
			return nil
		})
	}
	res, err = a.Provision(cpCtx(), upstream.ProvisionRequest{
		AccountID: "cp", RemoteSKU: "4", Cycle: "month", CustomerRef: "host-a", Options: map[string]string{"100": "501"},
	})
	if err != nil || res.Outcome != upstream.OutcomeRejected || saved.Step != "" {
		t.Fatalf("first-step reject: res=%+v err=%v saved=%+v", res, err, saved)
	}
	if capturedHost != "host-a" || capturedSubOpt != "501" {
		t.Fatalf("host/configoption mismatch: host=%q sub=%q", capturedHost, capturedSubOpt)
	}
	raw, _ := json.Marshal([]any{res, saved})
	for _, s := range []string{secret, token} {
		if strings.Contains(string(raw), s) {
			t.Fatal("leaked secret in result/checkpoint")
		}
	}

	// 3. Subsequent-step failure after add_to_shop must preserve positions & NOT return Rejected, and retry must NOT re-add or re-settle.
	failStage.Store("settle_reject")
	addCalls.Store(0)
	settleCalls.Store(0)
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomeUnknown || saved.Step != "settling" || fmt.Sprint(saved.Positions) != "[0 2]" {
		t.Fatalf("subsequent reject lost checkpoint: res=%+v saved=%+v", res, saved)
	}
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomeUnknown || addCalls.Load() != 1 || settleCalls.Load() != 1 {
		t.Fatalf("retry replayed add/settle: add=%d settle=%d", addCalls.Load(), settleCalls.Load())
	}

	// 4. Payment HTML error keeps checkpoint "paying"; retry does read-only host/list and never double-pays.
	saved = mofang.Checkpoint{}
	addCalls.Store(0)
	settleCalls.Store(0)
	payCalls.Store(0)
	failStage.Store("pay_html")
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomePending || res.RemoteTaskID != "88" || saved.Step != "paying" || saved.Order != "88" {
		t.Fatalf("pay html: res=%+v saved=%+v", res, saved)
	}
	// Retry after host is ready: only read-only /host/list, zero extra add/settle/pay!
	failStage.Store("")
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomeSucceeded || res.RemoteID != "44" || addCalls.Load() != 1 || settleCalls.Load() != 1 || payCalls.Load() != 1 {
		t.Fatalf("resume from paying: res=%+v add=%d settle=%d pay=%d", res, addCalls.Load(), settleCalls.Load(), payCalls.Load())
	}

	// 5. Renew interrupted after POST /host/renew: retry checks details read-only and never re-sends /host/renew.
	saved = mofang.Checkpoint{}
	failStage.Store("renew_drop")
	prev := time.Unix(2000000000, 0)
	renewReq := upstream.RenewRequest{Instance: upstream.InstanceRef{AccountID: "cp", RemoteID: "44"}, CycleUnit: "month", PreviousExpiresAt: prev}
	res, _ = a.Renew(cpCtx(), renewReq)
	if res.Outcome != upstream.OutcomeUnknown || saved.Step != "renewing" || renewCalls.Load() != 1 {
		t.Fatalf("renew drop: res=%+v saved=%+v calls=%d", res, saved, renewCalls.Load())
	}
	failStage.Store("renew_advanced")
	res, _ = a.Renew(cpCtx(), renewReq)
	if res.Outcome != upstream.OutcomeSucceeded || res.ExpiresAt.Unix() != 2100000000 || renewCalls.Load() != 1 {
		t.Fatalf("renew recover: res=%+v calls=%d", res, renewCalls.Load())
	}

	// 6. Reinstall accepts encoded "12|CentOS^CentOS-7.6.1810-x64" and plain "12", and redacts failures.
	failStage.Store("")
	res, err = a.Reinstall(ctx, upstream.ReinstallRequest{
		Instance: upstream.InstanceRef{AccountID: "cp", RemoteID: "44"},
		OSID:     "12|CentOS^CentOS-7.6.1810-x64",
		Password: rootPass,
	})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || capturedReinstallOS != "12" {
		t.Fatalf("encoded reinstall failed: res=%+v err=%v os=%q", res, err, capturedReinstallOS)
	}
	failStage.Store("reinstall_fail")
	res, err = a.Reinstall(ctx, upstream.ReinstallRequest{
		Instance: upstream.InstanceRef{AccountID: "cp", RemoteID: "44"},
		OSID:     "15",
		Password: rootPass,
	})
	rawReinstall, _ := json.Marshal(res)
	if err != nil || res.Outcome != upstream.OutcomeRejected || strings.Contains(string(rawReinstall), secret) || strings.Contains(string(rawReinstall), rootPass) {
		t.Fatalf("reinstall reject/redaction failed: res=%+v err=%v", res, err)
	}
}
