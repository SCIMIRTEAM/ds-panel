package mofangv10

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

func newTestAdapter(t *testing.T, cfg mofang.Config, creds mofang.Credentials, handler http.HandlerFunc) *Adapter {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	if cfg.Username == "" {
		cfg.Username = "demo-member"
	}
	return New(func(context.Context, string) (mofang.Account, error) {
		return mofang.Account{
			Config: cfg,
			Endpoint: platform.EndpointPolicy{
				ID:         "test-v10",
				BaseURL:    srv.URL,
				Status:     "enabled",
				AllowLocal: true,
			},
			Credentials: creds,
		}, nil
	}, &platform.OutboundProxy{Environment: "demo"})
}

func assertNoLeak(t *testing.T, text string, forbidden ...string) {
	t.Helper()
	for _, secret := range forbidden {
		if secret != "" && strings.Contains(text, secret) {
			t.Fatalf("leaked sensitive value %q in %q", secret, text)
		}
	}
}

func TestAuthReplayAndSecretRedaction(t *testing.T) {
	ctx := t.Context()
	for _, http401 := range []bool{true, false} {
		name := "envelope-401"
		if http401 {
			name = "http-401"
		}
		t.Run(name, func(t *testing.T) {
			secret := rand.Text()
			jwt1, jwt2 := "jwt-"+rand.Text(), "jwt-"+rand.Text()
			var logins atomic.Int32
			a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: secret}, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/auth" {
					var b map[string]any
					if json.NewDecoder(r.Body).Decode(&b) != nil || b["username"] != "demo-member" || b["password"] != secret {
						t.Error("unexpected auth body")
					}
					n := logins.Add(1)
					tok := jwt1
					if n >= 2 {
						tok = jwt2
					}
					fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, tok)
					return
				}
				if !strings.HasPrefix(r.URL.Path, "/console/v1/") {
					t.Errorf("missing console prefix: %s", r.URL.Path)
				}
				if r.Header.Get("Authorization") != "Bearer "+jwt2 {
					if http401 {
						w.WriteHeader(http.StatusUnauthorized)
						fmt.Fprintf(w, `{"msg":%q}`, secret)
					} else {
						fmt.Fprintf(w, `{"status":401,"msg":%q}`, secret)
					}
					return
				}
				fmt.Fprint(w, `{"status":200,"data":{"account":{"credit":"42.50"}}}`)
			})
			bal, err := a.Balance(ctx, "acct")
			if err != nil || bal != 4250 || logins.Load() != 2 {
				t.Fatalf("replay failed: bal=%d err=%v logins=%d", bal, err, logins.Load())
			}
		})
	}

	// Persistent 401 and 400 errors must never leak credentials or raw upstream msg.
	secret, op, rawMsg := rand.Text(), rand.Text(), "RAW_UPSTREAM_MSG_"+rand.Text()
	jwt := "jwt-" + rand.Text()
	a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: secret, OperatePassword: op}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth" {
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/account") {
			fmt.Fprintf(w, `{"status":401,"msg":%q}`, rawMsg)
			return
		}
		fmt.Fprintf(w, `{"status":400,"msg":%q}`, rawMsg)
	})
	if _, err := a.Balance(ctx, "acct"); err == nil {
		t.Fatal("expected auth failure")
	} else {
		assertNoLeak(t, err.Error(), secret, op, jwt, rawMsg)
	}
	res, err := a.Provision(ctx, upstream.ProvisionRequest{AccountID: "acct", RemoteSKU: "1", Cycle: "month"})
	if err != nil || res.Outcome != upstream.OutcomeRejected {
		t.Fatalf("expected rejected provision: %+v %v", res, err)
	}
	assertNoLeak(t, res.SafeMessage, secret, op, jwt, rawMsg)
}

func TestCatalogGroupsStockHTMLAndModules(t *testing.T) {
	ctx := t.Context()
	secret, jwt := rand.Text(), "jwt-"+rand.Text()
	var cloudDurCalls atomic.Int32
	a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: secret}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth" {
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+jwt {
			w.WriteHeader(401)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/console/v1")
		switch p {
		case "/product/group/first":
			fmt.Fprint(w, `{"status":200,"data":{"list":[{"id":1,"name":"计算"}]}}`)
		case "/product/group/second":
			if r.URL.Query().Get("id") != "1" {
				t.Errorf("unexpected first group id: %s", r.URL.Query().Get("id"))
			}
			fmt.Fprint(w, `{"status":200,"data":{"list":[{"id":2,"name":"标准区"}]}}`)
		case "/product":
			if r.URL.Query().Get("limit") != "100" {
				t.Errorf("unexpected limit: %s", r.URL.Query().Get("limit"))
			}
			if r.URL.Query().Get("page") == "1" {
				fmt.Fprint(w, `{"status":200,"data":{"count":6,"list":[
					{"id":10,"product_group_id":2,"name":"通用示例","description":"<p>内存：2GB</p>","stock_control":0,"qty":0},
					{"id":11,"name":"无分组云示例","res_module":"mf_cloud","stock_control":1,"qty":9},
					{"id":12,"name":"代理示例","module":"remf_finance_common","stock_control":1,"qty":2}
				]}}`)
			} else {
				fmt.Fprint(w, `{"status":200,"data":{"count":6,"list":[
					{"id":13,"name":"隐藏示例","hidden":1,"stock_control":1,"qty":50,"monthly":"10.00"},
					{"id":14,"name":"未知HTML示例","module":"custom_html","monthly":"5.20","stock_control":0},
					{"id":15,"name":"原始HTML示例","module":"custom_raw","monthly":"6.30","stock_control":0}
				]}}`)
			}
		case "/product/10":
			fmt.Fprint(w, `{"status":200,"data":{"product":{"id":10,"module":"idcsmart_common","stock_control":0}}}`)
		case "/product/10/stock":
			fmt.Fprint(w, `{"status":200,"data":{"stock_control":0,"qty":0}}`)
		case "/idcsmart_common/product/10/configoption":
			fmt.Fprint(w, `{"status":200,"data":{
				"cycles":{"monthly":"12.34","quarterly":"35.00","invalid":""},
				"custom_cycles":[{"id":99,"name":"年付","cycle_time":1,"cycle_unit":"year","cycle_amount":"120.05"}],
				"configoptions":[
					{"id":1,"option_name":"操作系统","option_type":"select","subs":[
						{"id":21,"option_name":"Debian 12","hidden":0,"price":"0"},
						{"id":22,"option_name":"收费镜像","hidden":0,"price":"9.99"},
						{"id":23,"option_name":"隐藏镜像","hidden":1,"price":"0"}
					]},
					{"id":2,"option_name":"CPU","option_type":"select","subs":[{"id":24,"option_name":"4核"}]}
				]
			}}`)
		case "/product/11":
			// Missing module on detail: must fall back to list res_module="mf_cloud".
			fmt.Fprint(w, `{"status":200,"data":{"product":{"id":11,"module":""}}}`)
		case "/product/11/stock":
			// Override qty from 9 -> 3 while stock_control stays 1.
			fmt.Fprint(w, `{"status":200,"data":{"stock_control":1,"qty":3}}`)
		case "/product/11/mf_cloud/image":
			fmt.Fprint(w, `{"status":200,"data":{"list":[
				{"name":"Ubuntu","image":[
					{"id":101,"name":"Ubuntu 22.04","charge":0,"is_market":0,"price":"0.00"},
					{"id":102,"name":"付费系统","charge":1,"is_market":0,"price":"10.00"},
					{"id":103,"name":"市场镜像","charge":0,"is_market":1,"price":"0.00"}
				]},
				{"name":"Debian","image":[
					{"id":104,"name":"Debian 12","charge":0,"is_market":0,"price":"0"}
				]}
			]}}`)
		case "/product/11/mf_cloud/duration":
			cloudDurCalls.Add(1)
			fmt.Fprint(w, `{"status":200,"data":[
				{"id":37,"name":"月付","num":1,"unit":"month","price":"0.29"},
				{"id":38,"name":"季付","num":3,"unit":"month","price":""},
				{"id":39,"name":"年付","num":1,"unit":"year","price":"99.95"}
			]}`)
		case "/product/12":
			fmt.Fprint(w, `{"status":200,"data":{"product":{"id":12,"module":"remf_finance_common"}}}`)
		case "/product/12/stock":
			fmt.Fprint(w, `{"status":200,"data":{"qty":5}}`)
		case "/product/12/remf_finance_common/order_page":
			// Top-level product and option (no data wrapper).
			fmt.Fprint(w, `{"status":200,"product":{"cycle":[{"billingcycle":"monthly","price":"15.00"},{"billingcycle":"quarterly","price":"40.50"}]},"option":[
				{"id":8,"option_type":5,"sub":{
					"Debian":{"child":[{"id":20,"version":"Debian 12","pricing":"0.00","hidden":0},{"id":21,"version":"Paid OS","pricing":"5.00","hidden":0}]},
					"CentOS":{"child":[{"id":22,"version":"CentOS 9","pricing":"0","hidden":0}]}
				}}
			]}`)
		case "/product/13":
			fmt.Fprint(w, `{"status":200,"data":{"product":{"id":13,"hidden":1,"stock_control":1,"qty":50}}}`)
		case "/product/13/stock":
			fmt.Fprint(w, `{"status":200,"data":{"stock_control":1,"qty":50}}`)
		case "/product/14":
			fmt.Fprint(w, `{"status":200,"data":{"product":{"id":14,"module":"custom_html"}}}`)
		case "/product/14/stock":
			http.NotFound(w, r)
		case "/product/14/config_option":
			// HTML inside JSON data.content must NEVER be parsed as options/prices.
			fmt.Fprint(w, `{"status":200,"data":{"content":"<div class=\"os\">FakeOS</div><input name=\"quarterly\" value=\"99.99\">"}}`)
		case "/product/15":
			fmt.Fprint(w, `{"status":200,"data":{"product":{"id":15,"module":"custom_raw"}}}`)
		case "/product/15/stock":
			http.NotFound(w, r)
		case "/product/15/config_option":
			// Raw HTML response must NOT fail the catalog.
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><html><body><form>raw html</form></body></html>`)
		default:
			t.Errorf("unexpected catalog path: %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	})

	items, err := a.ListCatalog(ctx, upstream.AccountRef{AccountID: "acct"})
	if err != nil || len(items) != 6 {
		t.Fatalf("catalog failed: len=%d err=%v", len(items), err)
	}

	// 10: idcsmart_common
	p10 := items[0]
	if p10.Group != "计算 / 标准区" || p10.Stock != -1 || !p10.Available || p10.MemoryMB != 2048 || p10.CPU != 4 {
		t.Fatalf("p10 mismatch: %+v", p10)
	}
	if p10.Costs["month"] != "1234" || p10.Costs["quarter"] != "3500" || p10.Costs["year"] != "12005" {
		t.Fatalf("p10 costs: %+v", p10.Costs)
	}
	if !reflect.DeepEqual(p10.Systems, []string{"Debian 12"}) {
		t.Fatalf("p10 systems: %+v", p10.Systems)
	}

	// 11: ungrouped mf_cloud via res_module fallback, stock overridden by /stock, images & durations
	p11 := items[1]
	if p11.Group != "" || p11.Stock != 3 || !p11.Available || cloudDurCalls.Load() != 1 {
		t.Fatalf("p11 mismatch: %+v durCalls=%d", p11, cloudDurCalls.Load())
	}
	if p11.Costs["month"] != "29" || p11.Costs["year"] != "9995" || p11.Costs["quarter"] != "" {
		t.Fatalf("p11 costs (precision/empty): %+v", p11.Costs)
	}
	if !reflect.DeepEqual(p11.Systems, []string{"Ubuntu 22.04", "Debian 12"}) {
		t.Fatalf("p11 systems: %+v", p11.Systems)
	}

	// 12: remf_finance_common top-level order_page + /stock qty update
	p12 := items[2]
	if p12.Stock != 5 || !p12.Available || p12.Costs["month"] != "1500" || p12.Costs["quarter"] != "4050" {
		t.Fatalf("p12 mismatch: %+v", p12)
	}
	if !reflect.DeepEqual(p12.Systems, []string{"CentOS 9", "Debian 12"}) {
		t.Fatalf("p12 systems: %+v", p12.Systems)
	}

	// 13: hidden=1 -> stock 0 & unavailable
	p13 := items[3]
	if p13.Stock != 0 || p13.Available {
		t.Fatalf("p13 hidden rule failed: %+v", p13)
	}

	// 14 & 15: HTML config_option must not fail catalog or pollute Systems/Costs
	p14, p15 := items[4], items[5]
	if len(p14.Systems) != 0 || p14.Costs["month"] != "520" || p14.Costs["quarter"] != "" || p14.Stock != -1 {
		t.Fatalf("p14 HTML leaked into catalog: %+v", p14)
	}
	if len(p15.Systems) != 0 || p15.Costs["month"] != "630" || p15.Stock != -1 {
		t.Fatalf("p15 raw HTML broke catalog: %+v", p15)
	}
}

func TestQuoteAndCommonCalculate(t *testing.T) {
	ctx := t.Context()
	// Duration validation: 28-31 days/month
	if !MatchesDuration("month", 0) || !MatchesDuration("month", 28*86400) || !MatchesDuration("month", 31*86400) {
		t.Fatal("valid month durations rejected")
	}
	if MatchesDuration("month", 27*86400) || MatchesDuration("month", 32*86400) || MatchesDuration("month", -1) {
		t.Fatal("invalid month durations accepted")
	}
	if !MatchesDuration("quarter", 90*86400) || MatchesDuration("quarter", 30*86400) {
		t.Fatal("quarter duration check failed")
	}
	if !MatchesDuration("year", 365*86400) || MatchesDuration("year", 180*86400) {
		t.Fatal("year duration check failed")
	}

	var durationSec atomic.Int32
	durationSec.Store(30 * 86400)
	var omitRenew atomic.Bool
	jwt := "jwt-" + rand.Text()
	a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: rand.Text()}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth" {
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
			return
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
		case "/product/7/config_option":
			if b["qty"] != float64(1) {
				t.Errorf("wrong qty: %v", b["qty"])
			}
			co, _ := b["config_options"].(map[string]any)
			if co["cycle"] != float64(2) {
				t.Errorf("expected numeric cycle 2, got %#v", co["cycle"])
			}
			if omitRenew.Load() {
				fmt.Fprintf(w, `{"status":200,"data":{"price":"12.34","duration":%d}}`, durationSec.Load())
			} else {
				fmt.Fprintf(w, `{"status":200,"data":{"price":"12.34","renew_price":"15.05","duration":%d}}`, durationSec.Load())
			}
		case "/idcsmart_common/product/7/configoption/calculate":
			if b["configoption"] == nil || b["cascade_configoption"] == nil {
				t.Errorf("missing calculate fields: %#v", b)
			}
			fmt.Fprint(w, `{"status":200,"data":{"cycles":{"monthly":"12.34","annually":"120.00"},"custom_cycles":[{"id":5,"name":"半年","cycle_time":6,"cycle_unit":"month","cycle_amount":"65.50"}]}}`)
		default:
			http.NotFound(w, r)
		}
	})

	q, err := a.Quote(ctx, QuoteRequest{
		AccountID:     "acct",
		ProductID:     "7",
		Cycle:         "month",
		UpstreamCycle: "2",
		ConfigOption:  map[string]any{"5": 4},
	})
	if err != nil || q.Price != 1234 || q.RenewPrice != 1505 || q.Duration != 30*86400 {
		t.Fatalf("quote failed: %+v err=%v", q, err)
	}
	omitRenew.Store(true)
	q, err = a.Quote(ctx, QuoteRequest{AccountID: "acct", ProductID: "7", Cycle: "month", UpstreamCycle: "2"})
	if err != nil || q.RenewPrice != 1234 {
		t.Fatalf("renew fallback failed: %+v err=%v", q, err)
	}
	// Invalid duration for month (10 days) must fail.
	durationSec.Store(10 * 86400)
	if _, err := a.Quote(ctx, QuoteRequest{AccountID: "acct", ProductID: "7", Cycle: "month", UpstreamCycle: "2"}); !errors.Is(err, errDurationMismatch) {
		t.Fatalf("expected duration mismatch, got %v", err)
	}

	calc, err := a.CalculateCommon(ctx, CommonCalculateRequest{
		AccountID:           "acct",
		ProductID:           "7",
		ConfigOption:        map[string]any{"5": 4},
		CascadeConfigOption: map[string]any{"6": map[string]any{"item_id": 11, "quantity": 1}},
	})
	if err != nil || calc.Cycles["monthly"] != 1234 || calc.Cycles["annually"] != 12000 || len(calc.CustomCycles) != 1 || calc.CustomCycles[0].Price != 6550 || calc.CustomCycles[0].Months != 6 {
		t.Fatalf("calculate failed: %+v err=%v", calc, err)
	}
}

func TestBalance(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		credit  string
		want    int64
		wantErr bool
	}{
		{"12.34", 1234, false},
		{"0.29", 29, false},
		{"0", 0, false},
		{"-5.50", -550, false},
		{"", 0, true},
		{"1e5", 0, true},
	} {
		jwt := "jwt-" + rand.Text()
		a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: rand.Text()}, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/auth" {
				fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
				return
			}
			fmt.Fprintf(w, `{"status":200,"data":{"account":{"credit":%q}}}`, tc.credit)
		})
		got, err := a.Balance(ctx, "acct")
		if (err != nil) != tc.wantErr || (!tc.wantErr && got != tc.want) {
			t.Errorf("credit=%q: got=%d err=%v want=%d wantErr=%v", tc.credit, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestProvisionPayGatewayOrderAndLookup(t *testing.T) {
	ctx := t.Context()
	op := rand.Text()
	jwt := "jwt-" + rand.Text()
	var settles, pays atomic.Int32
	var paid atomic.Bool
	var payCode atomic.Value
	payCode.Store("Unpaid")
	var hostStatus atomic.Value
	hostStatus.Store("Active")
	var orderResp atomic.Value
	orderResp.Store(`{"status":200,"data":{"order":{"id":81,"status":"Unpaid","items":[{"host_id":0}]}}}`)

	a := newTestAdapter(t, mofang.Config{Gateway: "wallet_pay"}, mofang.Credentials{APISecret: rand.Text(), OperatePassword: op}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth" {
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
			return
		}
		var b map[string]any
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&b)
		}
		switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
		case "/product/settle":
			settles.Add(1)
			if b["product_id"] != float64(7) || b["qty"] != float64(1) {
				t.Errorf("settle body: %#v", b)
			}
			co, _ := b["config_options"].(map[string]any)
			if co["auto_renew"] != float64(0) {
				t.Errorf("auto_renew not 0: %#v", co)
			}
			fmt.Fprint(w, `{"status":200,"data":{"order_id":81}}`)
		case "/pay":
			pays.Add(1)
			if b["id"] != float64(81) || b["gateway"] != "wallet_pay" {
				t.Errorf("pay body mismatch: %#v", b)
			}
			if _, has := b["use_credit"]; has {
				t.Error("pay must not send use_credit")
			}
			if _, has := b["client_operate_password"]; has {
				t.Error("pay must not send client_operate_password")
			}
			code := payCode.Load().(string)
			if code == "Paid" {
				paid.Store(true)
			}
			fmt.Fprintf(w, `{"status":200,"code":%q}`, code)
		case "/order/81":
			if paid.Load() {
				fmt.Fprint(w, orderResp.Load().(string))
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"order":{"id":81,"status":"Unpaid","items":[]}}}`)
		case "/host/51":
			fmt.Fprintf(w, `{"status":200,"data":{"host":{"id":51,"status":%q,"due_time":2000000000}}}`, hostStatus.Load().(string))
		default:
			t.Errorf("unexpected route: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	caps, err := a.Capabilities(ctx, upstream.AccountRef{})
	if err != nil || !caps.AsyncQuery || caps.Terminate || caps.Suspend || caps.Resume {
		t.Fatalf("unexpected v10 capabilities: %+v err=%v", caps, err)
	}

	// 1. Provision settles once, pay returns Unpaid -> Pending with order ID in RemoteTaskID.
	res, err := a.Provision(ctx, upstream.ProvisionRequest{AccountID: "acct", RemoteSKU: "7", Cycle: "month"})
	if err != nil || res.Outcome != upstream.OutcomePending || res.RemoteTaskID != "81" || settles.Load() != 1 || pays.Load() != 1 {
		t.Fatalf("expected pending after Unpaid: %+v err=%v settles=%d pays=%d", res, err, settles.Load(), pays.Load())
	}

	// 2. LookupOperation retries pay -> Paid -> reads order items[].host_id -> host Active -> Succeeded without re-settling!
	payCode.Store("Paid")
	orderResp.Store(`{"status":200,"data":{"order":{"id":81,"status":"Paid","items":[{"host_id":0},{"host_id":51},{"host_id":51}]}}}`)
	res, err = a.LookupOperation(ctx, upstream.OperationRef{AccountID: "acct", Action: "provision", RemoteTaskID: "81"})
	norm := upstream.NormalizeResult("provision", res, err, nil)
	if norm.Outcome != upstream.OutcomeSucceeded || norm.RemoteID != "51" || norm.RemoteTaskID != "81" || settles.Load() != 1 || pays.Load() != 2 {
		t.Fatalf("lookup recovery failed: %+v err=%v settles=%d pays=%d", norm, err, settles.Load(), pays.Load())
	}

	// 3. LookupOperation when order is already Paid must NOT call /pay again.
	res, err = a.LookupOperation(ctx, upstream.OperationRef{AccountID: "acct", Action: "provision", RemoteTaskID: "81"})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || pays.Load() != 2 || settles.Load() != 1 {
		t.Fatalf("lookup re-paid already-paid order: %+v pays=%d settles=%d", res, pays.Load(), settles.Load())
	}

	// 4. Multiple distinct host_ids in order.items -> order mismatch (OutcomeUnknown / ErrInvalidEvidence).
	orderResp.Store(`{"status":200,"data":{"order":{"id":81,"status":"Paid","items":[{"host_id":51},{"host_id":52}]}}}`)
	res, err = a.LookupOperation(ctx, upstream.OperationRef{AccountID: "acct", Action: "provision", RemoteTaskID: "81"})
	if err != nil || res.Outcome != upstream.OutcomeUnknown || res.ErrorCode != upstream.ErrInvalidEvidence {
		t.Fatalf("expected mismatch on multiple host_ids: %+v err=%v", res, err)
	}

	// 5. Order ID mismatch -> ErrInvalidEvidence.
	orderResp.Store(`{"status":200,"data":{"order":{"id":99,"status":"Paid","items":[{"host_id":51}]}}}`)
	res, err = a.LookupOperation(ctx, upstream.OperationRef{AccountID: "acct", Action: "provision", RemoteTaskID: "81"})
	if err != nil || res.Outcome != upstream.OutcomeUnknown || res.ErrorCode != upstream.ErrInvalidEvidence {
		t.Fatalf("expected mismatch on wrong order.id: %+v err=%v", res, err)
	}

	// 6. Pay response missing top-level code (only nested data.code) is NOT accepted as Paid!
	paid.Store(false)
	a2 := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: rand.Text()}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth" {
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
		case "/product/settle":
			fmt.Fprint(w, `{"status":200,"data":{"order_id":88}}`)
		case "/pay":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["gateway"] != "credit" {
				t.Errorf("default gateway should be credit, got %v", b["gateway"])
			}
			// Nested code only, missing top-level code: must NOT be treated as Paid.
			fmt.Fprint(w, `{"status":200,"data":{"code":"Paid"}}`)
		default:
			t.Errorf("unexpected call after unconfirmed pay: %s", r.URL.Path)
		}
	})
	res, err = a2.Provision(ctx, upstream.ProvisionRequest{AccountID: "acct", RemoteSKU: "7", Cycle: "month"})
	if err != nil || res.Outcome != upstream.OutcomeUnknown || res.RemoteTaskID != "88" {
		t.Fatalf("nested data.code must not confirm payment: %+v err=%v", res, err)
	}
}

func TestRenewWithOrderAndWithoutOrder(t *testing.T) {
	ctx := t.Context()
	op := rand.Text()
	jwt := "jwt-" + rand.Text()

	t.Run("with-order-unpaid-then-lookup", func(t *testing.T) {
		var renews, pays atomic.Int32
		var orderPaid atomic.Bool
		var due atomic.Int64
		due.Store(1900000000)

		a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: rand.Text(), OperatePassword: op}, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/auth" {
				fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
				return
			}
			var b map[string]any
			if r.Method == http.MethodPost {
				_ = json.NewDecoder(r.Body).Decode(&b)
			}
			switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
			case "/host/51":
				fmt.Fprintf(w, `{"status":200,"data":{"host":{"id":51,"status":"Active","due_time":%d}}}`, due.Load())
			case "/host/51/renew":
				if r.Method == http.MethodGet {
					fmt.Fprint(w, `{"status":200,"data":{"host":[{"price":"12.00","billing_cycle":"一个月","duration":2592000}]}}`)
					return
				}
				renews.Add(1)
				if b["billing_cycle"] != "一个月" || b["client_operate_password"] != op {
					t.Errorf("renew post mismatch: %#v", b)
				}
				fmt.Fprint(w, `{"status":200,"data":{"order_id":82}}`)
			case "/pay":
				n := pays.Add(1)
				if b["id"] != float64(82) || b["gateway"] != "credit" {
					t.Errorf("renew pay mismatch: %#v", b)
				}
				if _, has := b["client_operate_password"]; has {
					t.Error("pay must not send client_operate_password")
				}
				if _, has := b["use_credit"]; has {
					t.Error("pay must not send use_credit")
				}
				if n == 1 {
					fmt.Fprint(w, `{"status":200,"code":"Unpaid"}`)
					return
				}
				orderPaid.Store(true)
				due.Store(1902592000)
				fmt.Fprint(w, `{"status":200,"code":"Paid"}`)
			case "/order/82":
				st := "Unpaid"
				if orderPaid.Load() {
					st = "Paid"
				}
				fmt.Fprintf(w, `{"status":200,"data":{"order":{"id":82,"status":%q,"items":[{"host_id":51}]}}}`, st)
			default:
				http.NotFound(w, r)
			}
		})

		prev := time.Unix(1900000000, 0).UTC()
		req := upstream.RenewRequest{
			Instance:          upstream.InstanceRef{AccountID: "acct", RemoteID: "51"},
			CycleUnit:         "month",
			PreviousExpiresAt: prev,
		}
		res, err := a.Renew(ctx, req)
		if err != nil || res.Outcome != upstream.OutcomePending || res.RemoteTaskID != "82" || renews.Load() != 1 || pays.Load() != 1 {
			t.Fatalf("expected pending renew after Unpaid: %+v err=%v", res, err)
		}
		// LookupOperation pays order 82 and confirms due_time advanced without re-calling /host/51/renew.
		res, err = a.LookupOperation(ctx, upstream.OperationRef{AccountID: "acct", Action: "renew", RemoteTaskID: "82"})
		norm := upstream.NormalizeResult("renew", res, err, &prev)
		if norm.Outcome != upstream.OutcomeSucceeded || norm.ExpiresAt.Unix() != 1902592000 || renews.Load() != 1 || pays.Load() != 2 {
			t.Fatalf("renew lookup failed: %+v err=%v renews=%d pays=%d", norm, err, renews.Load(), pays.Load())
		}
	})

	t.Run("without-order-due-time-and-forbidden-and-ambiguity", func(t *testing.T) {
		var pays atomic.Int32
		var due atomic.Int64
		due.Store(1900000000)
		var renewPage atomic.Value
		renewPage.Store(`{"status":200,"renew_forbidden":1,"data":{"host":[{"price":"12","billing_cycle":"月付"}]}}`)

		a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: rand.Text()}, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/auth" {
				fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
				return
			}
			switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
			case "/host/3":
				fmt.Fprintf(w, `{"status":200,"data":{"host":{"id":3,"status":"Active","due_time":%d}}}`, due.Load())
			case "/host/3/renew":
				if r.Method == http.MethodGet {
					fmt.Fprint(w, renewPage.Load().(string))
					return
				}
				var b map[string]any
				_ = json.NewDecoder(r.Body).Decode(&b)
				if _, has := b["client_operate_password"]; has {
					t.Error("empty operate password should be omitted")
				}
				fmt.Fprint(w, `{"status":200,"data":{"order_id":0}}`)
			case "/pay":
				pays.Add(1)
				fmt.Fprint(w, `{"status":200,"code":"Paid"}`)
			default:
				http.NotFound(w, r)
			}
		})

		prev := time.Unix(1900000000, 0).UTC()
		req := upstream.RenewRequest{Instance: upstream.InstanceRef{AccountID: "acct", RemoteID: "3"}, CycleUnit: "month", PreviousExpiresAt: prev}

		// Top-level renew_forbidden -> rejected.
		res, _ := a.Renew(ctx, req)
		if res.Outcome != upstream.OutcomeRejected || res.ErrorCode != upstream.ErrNotSupported {
			t.Fatalf("expected forbidden reject: %+v", res)
		}

		// Ambiguous duration match (two non-exact cycles matching 1 month) -> rejected.
		renewPage.Store(`{"status":200,"data":{"host":[{"price":"12","billing_cycle":"一个月","duration":2592000},{"price":"13","billing_cycle":"30天","duration":2592000}]}}`)
		res, _ = a.Renew(ctx, req)
		if res.Outcome != upstream.OutcomeRejected || res.SafeMessage != errRenewAmbiguous.Error() {
			t.Fatalf("expected ambiguous cycle reject: %+v", res)
		}

		// Exact match priority wins even if another duration-matching row exists!
		renewPage.Store(`{"status":200,"data":{"host":[{"price":"13","billing_cycle":"30天","duration":2592000},{"price":"12","billing_cycle":"月付","duration":2592000}]}}`)
		// No order_id, due_time has NOT advanced -> Pending (NOT succeeded, no /pay call).
		res, err := a.Renew(ctx, req)
		if err != nil || res.Outcome != upstream.OutcomePending || pays.Load() != 0 {
			t.Fatalf("unchanged due_time must not succeed: %+v err=%v pays=%d", res, err, pays.Load())
		}
		// Once due_time advances, LookupOperation confirms without calling /pay or re-renewing.
		due.Store(1902592000)
		res, err = a.LookupOperation(ctx, upstream.OperationRef{AccountID: "acct", Action: "renew", RemoteTaskID: res.RemoteTaskID})
		norm := upstream.NormalizeResult("renew", res, err, &prev)
		if norm.Outcome != upstream.OutcomeSucceeded || norm.ExpiresAt.Unix() != 1902592000 || pays.Load() != 0 {
			t.Fatalf("due_time advance lookup failed: %+v err=%v", norm, err)
		}
	})
}

func TestHostModuleActionsControlsAndRefund(t *testing.T) {
	ctx := t.Context()
	for raw, want := range map[string]string{
		"Unpaid":    "pending",
		"Pending":   "pending",
		"Active":    "active",
		"Suspended": "suspended",
		"Deleted":   "deleted",
		"Failed":    "failed",
		"Weird":     "unknown",
	} {
		if got := NormalizeStatus(raw); got != want {
			t.Errorf("NormalizeStatus(%q) = %q, want %q", raw, got, want)
		}
	}

	jwt := "jwt-" + rand.Text()
	newPass := "Pass-" + rand.Text()
	var module atomic.Value
	module.Store("")
	var hostStatus atomic.Value
	hostStatus.Store("Active")
	var vncURL atomic.Value
	vncURL.Store("https://panel.invalid/console?token=abc")
	var refundPostCalled atomic.Bool

	a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: rand.Text()}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth" {
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
			return
		}
		var b map[string]any
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&b)
		}
		p := strings.TrimPrefix(r.URL.Path, "/console/v1")
		switch p {
		case "/host/8":
			fmt.Fprintf(w, `{"status":200,"data":{"host":{"id":8,"product_id":83,"name":"srv-8","module":%q,"status":%q,"due_time":2000000000,"addition":{"username":"root","port":22,"image_name":"Debian 12"}}}}`, module.Load().(string), hostStatus.Load().(string))
		case "/host/9":
			// Mismatched host.id!
			fmt.Fprint(w, `{"status":200,"data":{"host":{"id":99,"status":"Active","due_time":2000000000}}}`)
		case "/host":
			if r.URL.Query().Get("keywords") != "8" || r.URL.Query().Get("limit") != "100" {
				t.Errorf("unexpected host search query: %s", r.URL.RawQuery)
			}
			// Must strictly match id=8 and ignore id=18!
			fmt.Fprint(w, `{"status":200,"data":{"count":2,"list":[{"id":18,"module":"mf_cloud"},{"id":8,"module":"remf_finance_common"}]}}`)
		case "/host/8/ip":
			fmt.Fprint(w, `{"status":200,"data":{"dedicate_ip":"192.0.2.1","assign_ip":"192.0.2.2, 192.0.2.3","ip_num":3}}`)
		case "/product/83/remf_finance_common/order_page":
			fmt.Fprint(w, `{"status":200,"option":[{"id":2,"option_type":5,"sub":{"linux":{"child":[{"id":9,"version":"Debian 12","pricing":"0.00"}]}}}]}`)
		case "/idcsmart_common/host/8/provision/on", "/idcsmart_common/host/8/provision/off":
			fmt.Fprint(w, `{"status":200}`)
		case "/remf_finance_common/8/on", "/remf_finance_common/8/off", "/remf_finance_common/8/reboot",
			"/remf_finance_common/8/hard_off", "/remf_finance_common/8/hard_reboot":
			fmt.Fprint(w, `{"status":200}`)
		case "/remf_finance_common/8/status", "/remf_finance_dcim/8/status":
			if r.Method != http.MethodGet {
				t.Errorf("status must use GET, got %s", r.Method)
			}
			fmt.Fprint(w, `{"status":200,"data":{"status":"off"}}`)
		case "/remf_finance_common/8/vnc", "/remf_finance_dcim/8/vnc":
			fmt.Fprintf(w, `{"status":200,"data":{"url":%q}}`, vncURL.Load().(string))
		case "/remf_finance_common/8/crack_pass":
			if b["password"] != newPass || b["force"] != "off" || len(b) != 2 {
				t.Errorf("crack_pass fields mismatch: %#v", b)
			}
			fmt.Fprint(w, `{"status":200}`)
		case "/remf_finance_common/8/reinstall":
			if b["os"] != float64(9) || b["os_group"] != "linux" || len(b) != 2 {
				t.Errorf("reinstall fields mismatch: %#v", b)
			}
			fmt.Fprint(w, `{"status":200}`)
		case "/remf_finance_dcim/8/on", "/remf_finance_dcim/8/off", "/remf_finance_dcim/8/reboot":
			fmt.Fprint(w, `{"status":200}`)
		case "/refund/host/8/refund":
			if r.Method != http.MethodGet {
				refundPostCalled.Store(true)
			}
			fmt.Fprint(w, `{"status":200,"data":{"allow_refund":1,"refund_amount":"8.50","status":"ok"}}`)
		default:
			t.Errorf("unexpected host action route: %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	})

	ref := upstream.InstanceRef{AccountID: "acct", RemoteID: "8"}

	// 1. Host details with missing module -> fallback to /host?keywords=8 -> remf_finance_common + /ip + addition.
	info, err := a.Host(ctx, ref)
	if err != nil || info.Module != ModuleFinance || info.Username != "root" || info.Port != 22 || info.ImageName != "Debian 12" || info.IP != "192.0.2.1" || info.IPCount != 3 || len(info.IPs) != 3 {
		t.Fatalf("Host details mismatch: %+v err=%v", info, err)
	}

	// 2. Host ID mismatch rejected on SyncStatus and Host.
	if _, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "acct", RemoteID: "9"}); !errors.Is(err, ErrHostMismatch) {
		t.Fatalf("expected ErrHostMismatch, got %v", err)
	}

	// 3. SyncStatus maps Failed -> StatusUnknown (NOT StatusTerminated).
	hostStatus.Store("Failed")
	snap, err := a.SyncStatus(ctx, ref)
	if err != nil || snap.Status != upstream.StatusUnknown {
		t.Fatalf("Failed must map to StatusUnknown: %+v err=%v", snap, err)
	}
	hostStatus.Store("Active")

	// 4. remf_finance_common allows full action set + crack_pass + reinstall + VNC + PowerStatus.
	module.Store(ModuleFinance)
	for _, act := range []string{"on", "off", "reboot", "hard_off", "hard_reboot"} {
		res, err := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: act})
		if err != nil || res.Outcome != upstream.OutcomeSucceeded {
			t.Fatalf("finance power %s failed: %+v %v", act, res, err)
		}
	}
	if st, err := a.PowerStatus(ctx, ref); err != nil || st.Status != upstream.PowerOff {
		t.Fatalf("PowerStatus failed: %+v %v", st, err)
	}
	if res, err := a.ResetPassword(ctx, upstream.ResetPasswordRequest{Instance: ref, Password: newPass}); err != nil || res.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("ResetPassword failed: %+v %v", res, err)
	}
	if res, err := a.Reinstall(ctx, upstream.ReinstallRequest{Instance: ref, OSID: "9", OSGroup: "linux", Password: newPass}); err != nil || res.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("Reinstall with explicit group failed: %+v %v", res, err)
	}
	// Auto-lookup os_group from order_page when OSGroup is empty.
	if res, err := a.Reinstall(ctx, upstream.ReinstallRequest{Instance: ref, OSID: "9"}); err != nil || res.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("Reinstall with lookup group failed: %+v %v", res, err)
	}
	if u, err := a.VNC(ctx, ref); err != nil || u.PageURL != "https://panel.invalid/console?token=abc" {
		t.Fatalf("VNC valid URL failed: %q %v", u, err)
	}
	// VNC URL validation: reject non-http(s), missing host, userinfo, empty.
	for _, badURL := range []string{
		"",
		"javascript:alert(1)",
		"ftp://panel.invalid/vnc",
		"https:///no-host",
		"https://user:secret@panel.invalid/vnc",
		"https://panel.invalid/vnc\r\nX-Inject: 1",
	} {
		vncURL.Store(badURL)
		if _, err := a.VNC(ctx, ref); !errors.Is(err, ErrInvalidVNCURL) {
			t.Errorf("VNC accepted invalid URL %q: err=%v", badURL, err)
		} else {
			assertNoLeak(t, err.Error(), "secret", "user", badURL)
		}
	}
	vncURL.Store("http://panel.invalid:8080/vnc")
	if u, err := a.VNC(ctx, ref); err != nil || u.PageURL != "http://panel.invalid:8080/vnc" {
		t.Fatalf("VNC http URL failed: %q %v", u, err)
	}

	// 5. idcsmart_common: ONLY on/off allowed.
	module.Store(ModuleCommon)
	for _, act := range []string{"on", "off"} {
		if res, err := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: act}); err != nil || res.Outcome != upstream.OutcomeSucceeded {
			t.Fatalf("common power %s failed: %+v %v", act, res, err)
		}
	}
	for _, act := range []string{"reboot", "hard_off", "hard_reboot"} {
		if _, err := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: act}); !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("common should reject %s, got %v", act, err)
		}
	}
	if _, err := a.PowerStatus(ctx, ref); !errors.Is(err, upstream.ErrUnsupported) {
		t.Errorf("common PowerStatus should be unsupported, got %v", err)
	}
	if _, err := a.VNC(ctx, ref); !errors.Is(err, upstream.ErrUnsupported) {
		t.Errorf("common VNC should be unsupported, got %v", err)
	}
	if _, err := a.ResetPassword(ctx, upstream.ResetPasswordRequest{Instance: ref, Password: newPass}); !errors.Is(err, upstream.ErrUnsupported) {
		t.Errorf("common ResetPassword should be unsupported, got %v", err)
	}
	if _, err := a.Reinstall(ctx, upstream.ReinstallRequest{Instance: ref, OSID: "9", OSGroup: "linux"}); !errors.Is(err, upstream.ErrUnsupported) {
		t.Errorf("common Reinstall should be unsupported, got %v", err)
	}

	// 6. remf_finance_dcim: ONLY on/off/reboot/status/vnc allowed.
	module.Store(ModuleFinanceDCIM)
	for _, act := range []string{"on", "off", "reboot"} {
		if res, err := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: act}); err != nil || res.Outcome != upstream.OutcomeSucceeded {
			t.Fatalf("dcim power %s failed: %+v %v", act, res, err)
		}
	}
	if st, err := a.PowerStatus(ctx, ref); err != nil || st.Status != upstream.PowerOff {
		t.Fatalf("dcim PowerStatus failed: %+v %v", st, err)
	}
	if _, err := a.VNC(ctx, ref); err != nil {
		t.Fatalf("dcim VNC failed: %v", err)
	}
	for _, act := range []string{"hard_off", "hard_reboot"} {
		if _, err := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: act}); !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("dcim should reject %s, got %v", act, err)
		}
	}
	if _, err := a.ResetPassword(ctx, upstream.ResetPasswordRequest{Instance: ref, Password: newPass}); !errors.Is(err, upstream.ErrUnsupported) {
		t.Errorf("dcim ResetPassword should be unsupported, got %v", err)
	}
	if _, err := a.Reinstall(ctx, upstream.ReinstallRequest{Instance: ref, OSID: "9", OSGroup: "linux"}); !errors.Is(err, upstream.ErrUnsupported) {
		t.Errorf("dcim Reinstall should be unsupported, got %v", err)
	}

	// 7. mf_cloud and unknown modules: NO operations allowed.
	for _, mod := range []string{ModuleCloud, "unknown_mod"} {
		module.Store(mod)
		if _, err := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: "on"}); !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("%s Power should be unsupported, got %v", mod, err)
		}
		if _, err := a.PowerStatus(ctx, ref); !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("%s PowerStatus should be unsupported, got %v", mod, err)
		}
		if _, err := a.VNC(ctx, ref); !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("%s VNC should be unsupported, got %v", mod, err)
		}
		if _, err := a.ResetPassword(ctx, upstream.ResetPasswordRequest{Instance: ref, Password: newPass}); !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("%s ResetPassword should be unsupported, got %v", mod, err)
		}
		if _, err := a.Reinstall(ctx, upstream.ReinstallRequest{Instance: ref, OSID: "9", OSGroup: "linux"}); !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("%s Reinstall should be unsupported, got %v", mod, err)
		}
	}

	// 8. Suspend / Resume / Terminate remain unsupported; RefundInfo is read-only.
	for _, err := range []error{
		func() error { _, e := a.Suspend(ctx, upstream.SuspendRequest{Instance: ref}); return e }(),
		func() error { _, e := a.Resume(ctx, upstream.ResumeRequest{Instance: ref}); return e }(),
		func() error { _, e := a.Terminate(ctx, upstream.TerminateRequest{Instance: ref}); return e }(),
		func() error {
			_, e := a.LookupOperation(ctx, upstream.OperationRef{AccountID: "acct", Action: "terminate"})
			return e
		}(),
	} {
		if !errors.Is(err, upstream.ErrUnsupported) {
			t.Errorf("expected ErrUnsupported, got %v", err)
		}
	}
	refInfo, err := a.RefundInfo(ctx, ref)
	if err != nil || !refInfo.AllowRefund || refInfo.AmountMinor != 850 || refundPostCalled.Load() {
		t.Fatalf("RefundInfo failed: %+v err=%v post=%v", refInfo, err, refundPostCalled.Load())
	}
}

func TestGatewayConfigValidation(t *testing.T) {
	// V10 allows empty (defaults to credit) or alphanumeric/underscore up to 64 chars.
	c := mofang.Config{Username: "demo"}
	if !c.Normalize(mofang.V10) || c.EffectiveGateway() != "credit" {
		t.Fatalf("default v10 gateway failed: %+v", c)
	}
	c = mofang.Config{Username: "demo", Gateway: "  credit_v2  "}
	if !c.Normalize(mofang.V10) || c.Gateway != "credit_v2" || c.EffectiveGateway() != "credit_v2" {
		t.Fatalf("custom v10 gateway failed: %+v", c)
	}
	for _, bad := range []string{"bad!gw", "bad gw", "bad/gw", strings.Repeat("a", 65), "支付"} {
		badCfg := mofang.Config{Username: "demo", Gateway: bad}
		if badCfg.Normalize(mofang.V10) {
			t.Errorf("accepted invalid v10 gateway: %q", bad)
		}
	}
	// Finance adapter must reject gateway.
	fin := mofang.Config{Username: "demo", Gateway: "credit"}
	if fin.Normalize(mofang.Finance) {
		t.Fatal("mofang-finance must reject gateway")
	}
	finOK := mofang.Config{Username: "demo"}
	if !finOK.Normalize(mofang.Finance) || finOK.APIMode != "auto" {
		t.Fatalf("valid mofang-finance rejected: %+v", finOK)
	}
}

func TestPricePrecisionAndDetailIDMismatch(t *testing.T) {
	for raw, want := range map[string]string{
		"0":                     "0",
		"0.00":                  "0",
		"0.29":                  "29",
		"0.005":                 "1",
		"12.345":                "1235",
		"92233720368547758.07":  "9223372036854775807",
		"92233720368547758.08":  "",
		"92233720368547758.075": "",
		"-1":                    "",
		"":                      "",
		"1e6":                   "",
	} {
		got, ok := parseMinor(raw)
		if (want != "") != ok || got != want {
			t.Errorf("parseMinor(%q) = (%q, %v), want (%q, %v)", raw, got, ok, want, want != "")
		}
	}

	ctx := t.Context()
	secret, jwt := rand.Text(), "jwt-"+rand.Text()
	a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: secret}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth" {
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, jwt)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
		case "/product/group/first":
			fmt.Fprint(w, `{"status":200,"data":{"list":[]}}`)
		case "/product":
			fmt.Fprintf(w, `{"status":200,"data":{"list":[{"id":20,"name":"安全示例","description":"%s %s","monthly":"1.23","stock_control":0}]}}`, secret, jwt)
		case "/product/20":
			// Mismatched product.id=999 must be ignored and must not override stock or costs.
			fmt.Fprint(w, `{"status":200,"data":{"product":{"id":999,"stock_control":1,"qty":1,"monthly":"99.99"}}}`)
		default:
			http.NotFound(w, r)
		}
	})
	items, err := a.ListCatalog(ctx, upstream.AccountRef{AccountID: "acct"})
	if err != nil || len(items) != 1 {
		t.Fatalf("catalog failed: %+v %v", items, err)
	}
	assertNoLeak(t, items[0].Description, secret, jwt)
	if items[0].Stock != -1 || items[0].Costs["month"] != "123" {
		t.Fatalf("mismatched detail polluted item: %+v", items[0])
	}
}
