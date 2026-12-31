package mofangfinance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// recorded samples follow the published request and response shapes of the
// member API: the /v1 client dialect and the frontend dialect.

func TestV1DocumentedSamples(t *testing.T) {
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hits = append(hits, r.Method+" "+r.URL.Path+" "+string(b)+" "+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/login_api":
			f, _ := url.ParseQuery(string(b))
			if f.Get("account") != "a@b.c" || f.Get("password") != "key" {
				t.Fatalf("login form %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok", "msg": "ok"})
		case r.URL.Path == "/v1/user":
			if r.Header.Get("Authorization") != "JWT tok" {
				t.Fatalf("auth %s", r.Header.Get("Authorization"))
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"client": map[string]any{"email": "a@b.c", "credit": "12.50"}}})
		case r.URL.Path == "/v1/cart/clear":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		case r.URL.Path == "/v1/cart/products":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		case r.URL.Path == "/v1/cart/checkout":
			f, _ := url.ParseQuery(string(b))
			if f.Get("payment") != "credit" || f.Get("position[0]") != "0" {
				t.Fatalf("checkout %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"invoiceid": 551197}})
		case r.URL.Path == "/v1/invoices/551197/fund":
			json.NewEncoder(w).Encode(map[string]any{"status": 1001, "data": map[string]any{"hostid": []int{619}, "url": "servicedetail?id=619"}})
		case r.URL.Path == "/v1/productsconfig":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{
				"id": 1, "name": "云", "cycle": []any{map[string]any{"billingcycle": "monthly", "product_price": "10.00", "setup_fee": "0.00"}},
				"configoptions": []any{map[string]any{"id": 5, "name": "操作系统", "type": 5, "sub": map[string]any{
					"CentOS": map[string]any{"child": []any{map[string]any{"id": 85259, "version": "CentOS-7.6.1810-x64", "pricing": "0.00"}}},
				}}},
			}}})
		case strings.HasSuffix(r.URL.Path, "/module/reinstall") && r.Method == http.MethodGet:
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"os": []any{
				map[string]any{"os_id": 85259, "name": "CentOS-7.6.1810-x64", "group_name": "CentOS"},
			}}})
		case strings.HasSuffix(r.URL.Path, "/module/on"):
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		case strings.HasSuffix(r.URL.Path, "/module/repassword"):
			f, _ := url.ParseQuery(string(b))
			if f.Get("password") != "Abcdefg1" {
				t.Fatalf("password %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		case strings.HasSuffix(r.URL.Path, "/module/rescue"):
			f, _ := url.ParseQuery(string(b))
			if f.Get("rescue_id") != "1" {
				t.Fatalf("rescue %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		case strings.HasSuffix(r.URL.Path, "/module/charts"):
			if !strings.Contains(r.URL.RawQuery, "start=") || !strings.Contains(r.URL.RawQuery, "type=cpu") {
				t.Fatalf("charts %s", r.URL.RawQuery)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{
				"unit": "%", "chart_type": "line", "label": "CPU",
				"list": []any{map[string]any{"time": "1644401280000", "value": "12.5"}},
			}})
		case strings.HasSuffix(r.URL.Path, "/module/vnc"):
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"url": "wss://up.example/vnc"}})
		case strings.HasSuffix(r.URL.Path, "/module/status"):
			if r.URL.Query().Get("type") != "host" {
				t.Fatalf("status query %s", r.URL.RawQuery)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"status": "on"}})
		case strings.HasSuffix(r.URL.Path, "/renew") && r.Method == http.MethodPost:
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"invoiceid": 9, "payment": "WxPay"}})
		case r.URL.Path == "/v1/invoices/9/fund":
			json.NewEncoder(w).Encode(map[string]any{"status": 1001, "data": map[string]any{"hostid": []int{619}}})
		case strings.HasSuffix(r.URL.Path, "/cancel"):
			f, _ := url.ParseQuery(string(b))
			if f.Get("type") != "Immediate" || f.Get("reason") == "" {
				t.Fatalf("cancel %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		case strings.HasSuffix(r.URL.Path, "/logs"):
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"total": 1, "list": []any{
				map[string]any{"id": 1, "user": "example", "description": "开机", "ipaddr": "192.168.1.1", "create_time": 1639979575},
			}}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": "unexpected " + r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key", Options: map[string]string{"api_style": "v1"}})
	ctx := context.Background()
	acc, err := c.Account(ctx)
	if err != nil || acc.Balance != 1250 || acc.Username != "a@b.c" {
		t.Fatalf("account %+v %v", acc, err)
	}
	products, err := c.Products(ctx)
	if err == nil {
		t.Fatal("products should fail without /v1/products")
	}
	_ = products
	cfg, err := c.productConfig(ctx, "1")
	if err != nil {
		t.Fatal(err)
	}
	subs := parseSubs(cfg.Products.Configoptions[0].Sub)
	if len(subs) != 1 || subs[0].OptionName != "CentOS-7.6.1810-x64" || string(subs[0].ID) != "85259" {
		t.Fatalf("os subs %+v", subs)
	}
	res, err := c.CreateOrder(ctx, OrderRequest{ProductID: "1", Cycle: "monthly", Hostname: "web", Password: "Abcdefg1"})
	if err != nil || res.InvoiceID != "551197" || res.HostID != "619" {
		t.Fatalf("order %+v %v", res, err)
	}
	oses, err := c.OSList(ctx, "619")
	if err != nil || len(oses) != 1 || oses[0].ID != "85259" || oses[0].Family != "CentOS" {
		t.Fatalf("os %+v %v", oses, err)
	}
	if err := c.Power(ctx, "619", PowerOn); err != nil {
		t.Fatal(err)
	}
	if st, err := c.Status(ctx, "619"); err != nil || st != "on" {
		t.Fatalf("status %s %v", st, err)
	}
	if err := c.ResetPassword(ctx, "619", "Abcdefg1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rescue(ctx, "619", true, ""); err != nil {
		t.Fatal(err)
	}
	pts, err := c.Monitor(ctx, "619", "cpu", time.Unix(1644401280, 0), time.Unix(1645092240, 0))
	if err != nil || len(pts) != 1 || pts[0].V["cpu"] != 12.5 || pts[0].T != 1644401280 {
		t.Fatalf("chart %+v %v", pts, err)
	}
	info, err := c.VNC(ctx, "619")
	if err != nil || info.WebsocketURL != "wss://up.example/vnc" {
		t.Fatalf("vnc %+v %v", info, err)
	}
	if err := c.Renew(ctx, "619", "monthly"); err != nil {
		t.Fatal(err)
	}
	if err := c.Terminate(ctx, "619"); err != nil {
		t.Fatal(err)
	}
	logs, err := c.Logs(ctx, "619")
	if err != nil || len(logs) != 1 || logs[0].Detail != "开机" {
		t.Fatalf("logs %+v %v", logs, err)
	}
	joined := strings.Join(hits, "\n")
	for _, want := range []string{"POST /v1/login_api", "GET /v1/user", "DELETE /v1/cart/clear", "POST /v1/cart/products", "POST /v1/cart/checkout", "POST /v1/invoices/551197/fund", "GET /v1/hosts/619/module/reinstall", "PUT /v1/hosts/619/module/repassword", "GET /v1/hosts/619/module/charts"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in\n%s", want, joined)
		}
	}
}

func TestRenewRetriesTheSameInvoice(t *testing.T) {
	renews := 0
	pays := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/host/renew":
			renews++
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"invoiceid": 9}})
		case "/apply_credit":
			pays++
			if pays == 1 {
				json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": "余额不足"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key"})
	saved := ""
	c.UseRenewInvoice("", func(ctx context.Context, id string) error { saved = id; return nil })
	if err := c.Renew(context.Background(), "7", "monthly"); !errors.Is(err, ErrInvoiceUnpaid) || saved != "9" {
		t.Fatalf("first renew err=%v saved=%s", err, saved)
	}
	c.UseRenewInvoice(saved, func(ctx context.Context, id string) error {
		t.Fatal("second renew created another invoice")
		return nil
	})
	if err := c.Renew(context.Background(), "7", "monthly"); err != nil {
		t.Fatal(err)
	}
	c.UseRenewInvoice("invalid", nil)
	if err := c.Renew(context.Background(), "7", "monthly"); !errors.Is(err, ErrOrderMismatch) {
		t.Fatal("invalid invoice not rejected", err)
	}
	if renews != 1 || pays != 2 {
		t.Fatalf("renews=%d pays=%d", renews, pays)
	}
}

func TestSettleMismatchDoesNotPay(t *testing.T) {
	paid := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/cart/get_product_config":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{"configoptions": []any{}}}})
		case "/cart/add_to_shop":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"pos": 0}})
		case "/cart/settle":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"invoiceid": 3}})
		case "/host/list":
			if r.URL.Query().Get("page") == "2" {
				w.Write([]byte(`{"status":200,"data":{"list":[]}}`))
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"list": []any{
				map[string]any{"id": 8, "invoice_id": 3, "productid": 99},
			}}})
		case "/apply_credit":
			paid = true
			json.NewEncoder(w).Encode(map[string]any{"status": 200})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key"})
	cleared := false
	c.UseOrderInvoice("", false, func(context.Context, string) error { return nil }, func(context.Context) error { cleared = true; return nil }, func(context.Context) error { return nil })
	_, err := c.CreateOrder(context.Background(), OrderRequest{ProductID: "1", Cycle: "monthly", Hostname: "web"})
	if err == nil || paid || !cleared {
		t.Fatalf("err=%v paid=%v cleared=%v", err, paid, cleared)
	}
}

func TestLegacyDocumentedSamples(t *testing.T) {
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hits = append(hits, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			if r.Header.Get("Origin") == "" || r.Header.Get("Referer") == "" {
				t.Fatalf("missing origin/referer")
			}
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["username"] != "a@b.c" || m["password"] != "key" {
				t.Fatalf("legacy login %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/user_info":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"username": "reseller", "credit": "8.00"}})
		case "/cart/get_product_config":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"products": map[string]any{"id": 1, "configoptions": []any{}}}})
		case "/cart/add_to_shop":
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["host"] != "web" || m["checkout"] != float64(1) {
				t.Fatalf("add %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"i": 0}})
		case "/cart/settle":
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["checkout"] != float64(1) {
				t.Fatalf("settle %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"invoiceid": 3}})
		case "/apply_credit":
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["invoiceid"] != float64(3) && m["invoiceid"] != float64(4) || m["use_credit"] != float64(1) || m["enough"] != float64(1) {
				t.Fatalf("credit %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{}})
		case "/host/list":
			if r.URL.Query().Get("page") == "2" {
				w.Write([]byte(`{"status":200,"data":{"list":[]}}`))
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"list": []any{
				map[string]any{"id": 7, "domain": "web", "invoice_id": 3, "productid": 1, "domainstatus": "Pending"},
			}}})
		case "/provision/default":
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["is_api"] != float64(1) {
				t.Fatalf("provision %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"status": "on"}})
		case "/host/renew":
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["billingcycles"] != "monthly" || m["hostid"] != float64(7) {
				t.Fatalf("renew %s", b)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"invoiceid": 4}})
		case "/provision/chart/7":
			if r.URL.Query().Get("type") != "cpu" {
				t.Fatalf("chart %s", r.URL.RawQuery)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"unit": "%", "list": []any{map[string]any{"time": "1000", "value": "3"}}}})
		case "/dcim/on":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key", Options: map[string]string{"api_style": "legacy"}})
	ctx := context.Background()
	acc, err := c.Account(ctx)
	if err != nil || acc.Balance != 800 {
		t.Fatalf("account %+v %v", acc, err)
	}
	res, err := c.CreateOrder(ctx, OrderRequest{ProductID: "1", Cycle: "monthly", Hostname: "web", Password: "Abcdefg1"})
	if err != nil || res.HostID != "7" || res.InvoiceID != "3" {
		t.Fatalf("order %+v %v", res, err)
	}
	if err := c.Power(ctx, "7", PowerOn); err != nil {
		t.Fatal(err)
	}
	if err := c.Renew(ctx, "7", "monthly"); err != nil {
		t.Fatal(err)
	}
	if err := c.Terminate(ctx, "7"); err != nil {
		t.Fatal(err)
	}
	pts, err := c.Monitor(ctx, "7", "cpu", time.Unix(1, 0), time.Unix(2, 0))
	if err != nil || len(pts) != 1 || pts[0].V["cpu"] != 3 {
		t.Fatalf("chart %+v %v", pts, err)
	}
	dcim := newTestClient(Credentials{BaseURL: srv.URL, Username: "a@b.c", Secret: "key", Options: map[string]string{"api_style": "legacy", "control": "dcim"}})
	if err := dcim.Power(ctx, "7", PowerOn); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(hits, "\n")
	for _, want := range []string{"POST /zjmf_api_login", "GET /user_info", "POST /cart/add_to_shop", "POST /cart/settle", "POST /apply_credit", "POST /provision/default", "POST /host/renew", "GET /provision/chart/7", "POST /dcim/on"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in\n%s", want, joined)
		}
	}
}

func TestV1RenewCheckpointsBeforeFunding(t *testing.T) {
	orders, pays := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/login_api":
			io.WriteString(w, `{"status":200,"jwt":"mock"}`)
		case "/v1/hosts/7/renew":
			orders++
			io.WriteString(w, `{"status":200,"data":{"invoiceid":77}}`)
		case "/v1/invoices/77/fund":
			pays++
			if pays == 1 {
				io.WriteString(w, `{"status":400,"msg":"余额不足"}`)
				return
			}
			io.WriteString(w, `{"status":1001,"data":{}}`)
		default:
			t.Error("unexpected request", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Options: map[string]string{"api_style": "v1"}})
	var saved string
	c.UseRenewInvoice("", func(ctx context.Context, id string) error { saved = id; return context.Canceled })
	if err := c.Renew(context.Background(), "7", "monthly"); err == nil || saved != "77" || pays != 0 {
		t.Fatal("paid without a durable invoice", err)
	}
	c.UseRenewInvoice(saved, func(context.Context, string) error { t.Fatal("created a second invoice"); return nil })
	if err := c.Renew(context.Background(), "7", "monthly"); !errors.Is(err, ErrInvoiceUnpaid) {
		t.Fatal("lost explicit refusal", err)
	}
	if err := c.Renew(context.Background(), "7", "monthly"); err != nil || orders != 1 || pays != 2 {
		t.Fatal("failed to reuse invoice", err)
	}
}

func TestAddonInvoiceSavedBeforePay(t *testing.T) {
	var paid bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/login_api":
			io.WriteString(w, `{"status":200,"jwt":"mock"}`)
		case "/v1/hosts/7/actions/upgradeconfig":
			io.WriteString(w, `{"status":200,"data":{"host":[{"id":12,"option_name":"IP","qty":1}]}}`)
		case "/v1/hosts/7/actions/upgradeconfig/checkout":
			io.WriteString(w, `{"status":200,"data":{"invoiceid":55}}`)
		case "/v1/invoices/55/fund":
			paid = true
			io.WriteString(w, `{"status":1001,"data":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Options: map[string]string{"api_style": "v1"}})
	c.UseAddonInvoice(func(_ context.Context, id string) error {
		if id != "55" {
			t.Fatal("wrong invoice")
		}
		return context.Canceled
	})
	if err := c.Addon(context.Background(), "7", "ip", 1); !errors.Is(err, context.Canceled) || paid {
		t.Fatal("invoice checkpoint bypassed", err)
	}
}
