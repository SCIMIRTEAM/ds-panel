package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/services"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
	"ds-panel/internal/upstream/mofangfinance"
	"ds-panel/internal/upstream/mofangv10"
)

func TestMofangAccounts(t *testing.T) {
	owner, db, vault := configuredSiteWithVault(t, "demo", true)
	owner.fresh()
	secret, op, jwt := randomTestSecret(t), randomTestSecret(t), randomTestSecret(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result data
		switch r.URL.Path {
		case "/zjmf_api_login", "/api/v1/auth":
			var body data
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["password"] != secret || body["username"] != "演示会员" {
				t.Error("unexpected credentials")
				w.WriteHeader(401)
				return
			}
			result = data{"jwt": jwt}
		case "/cart/all":
			result = data{"products": []data{{"id": 1, "name": "分组", "products": []data{}}}}
		case "/cart/index", "/console/v1/product":
			sku := 2
			if r.URL.Path == "/console/v1/product" {
				sku = 3
			}
			result = data{"products": []data{{"id": sku, "name": "测试商品", "description": secret + " " + jwt, "billingcycle": "monthly", "product_price": "1.23", "stock_control": 0}}}
		case "/console/v1/product/group/first":
			result = data{"list": []data{}}
		default:
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(data{"status": 200, "data": result})
	}))
	defer srv.Close()
	owner.do("admin/upstreams/endpoints", data{"id": "member", "name": "本地接口", "baseUrl": srv.URL, "status": "enabled", "allowLocal": true}, 200)
	const path = "admin/upstreams"
	in := data{"name": "演示账号", "status": "enabled", "endpointId": "member", "apiSecret": secret, "pluginId": "generic-rest"}
	id := owner.do(path, in, 200)["id"].(string)
	req := data{"accountId": id}
	missing := owner.do("admin/catalog/pull", req, 422)
	if missing["error"] != "catalog_unsupported" || missing["message"] != "该上游未提供商品目录接口" {
		t.Fatal("missing catalog classification")
	}
	delete(in, "apiSecret")
	in["username"] = "演示会员"
	in["id"] = id
	for i, plugin := range []string{"mofang-finance", "mofang-v10"} {
		in["version"], in["pluginId"] = i+1, plugin
		if i == 1 {
			in["operatePassword"] = op
			execTest(t, db, "UPDATE ds_panel.sessions SET reauthenticated_at=now()-interval '10 minutes' WHERE user_id=$1", owner.id)
			if owner.do(path, in, 403)["error"] != "reauth_required" {
				t.Fatal("missing operate password reauthentication")
			}
			owner.fresh()
		}
		owner.do(path, in, 200)
		owner.do("admin/catalog/pull", req, 200)
		dir := owner.do("admin/catalog?accountId="+id, nil, 200)["directory"].(data)
		if len(dir["items"].([]any)) != 1 {
			t.Fatal("unexpected catalog")
		}
		sku := dir["items"].([]any)[0].(data)["remoteSku"]
		owner.do("admin/catalog/import", data{"accountId": id, "revision": dir["revision"], "items": []data{{"remoteSku": sku, "prices": data{"month": "123"}}}}, 200)
		list := owner.do(path, nil, 200)
		var acc data
		for _, row := range list["upstreams"].([]any) {
			if row.(data)["id"] == id {
				acc = row.(data)
				break
			}
		}
		if acc["pluginId"] != plugin || acc["mofang"].(data)["username"] != "演示会员" || acc["capabilities"].(data)["terminate"] != false {
			t.Fatal("bad account summary")
		}
		var cfg string
		if err := db.QueryRow("SELECT config::text FROM ds_panel.upstream_accounts WHERE id=$1", id).Scan(&cfg); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal([]any{list, dir, cfg})
		for _, value := range []string{op, secret, jwt, "apiSecret", "operatePassword"} {
			if bytes.Contains(raw, []byte(value)) {
				t.Fatal("sensitive field in public data")
			}
		}
		owner.do(path, data{"pluginId": plugin, "username": "演示会员", "name": plugin, "status": "enabled", "endpointId": "member", "apiSecret": secret}, 200)
	}
	// Rotating only the API secret keeps the separate operation password.
	delete(in, "operatePassword")
	in["version"], in["apiSecret"] = 3, randomTestSecret(t)
	in["timeoutSeconds"] = 61
	owner.do(path, in, 422)
	in["timeoutSeconds"] = 60
	owner.do(path, in, 200)
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	account, err := mofang.PGLoader(db, vault, mofang.V10)(t.Context(), id)
	if err != nil || account.Credentials.APISecret != in["apiSecret"] || account.Credentials.OperatePassword != op || account.TimeoutSeconds != 60 {
		t.Fatal("credential rotation lost account settings")
	}
	// Gateway validation, preservation when omitted, update, and explicit clear.
	delete(in, "apiSecret")
	in["version"], in["gateway"] = 4, "bad gateway!"
	owner.do(path, in, 422)
	in["gateway"] = "wallet_v2"
	owner.do(path, in, 200)
	delete(in, "gateway")
	in["version"], in["name"] = 5, "演示账号改名"
	owner.do(path, in, 200)
	account, err = mofang.PGLoader(db, vault, mofang.V10)(t.Context(), id)
	if err != nil || account.Gateway != "wallet_v2" {
		t.Fatalf("gateway not preserved on edit: %+v %v", account.Config, err)
	}
	in["version"], in["gateway"] = 6, ""
	owner.do(path, in, 200)
	account, err = mofang.PGLoader(db, vault, mofang.V10)(t.Context(), id)
	if err != nil || account.Gateway != "" {
		t.Fatalf("gateway not cleared on explicit empty: %+v %v", account.Config, err)
	}
	requireSQL(t, db, `SELECT count(*)=2 FROM ds_panel.products WHERE source_sku IN ('2','3')`)
}

func TestMofangWorkerCheckpointsAndV10Termination(t *testing.T) {
	owner, db, vault := configuredSiteWithVault(t, "demo", true)
	owner.fresh()
	buyer := owner.member("buyer")
	buyer.postKeyed(creditPath, "mofang-topup", topup("50000"), 200)

	secret, op, jwt := randomTestSecret(t), randomTestSecret(t), randomTestSecret(t)
	var finAdds, finSettles, finPays, finRenews, v10Settles, v10Pays, v10Refunds atomic.Int32
	var finPayDrop, finRenewDrop, finRenewed, v10Refund404, v10HostDeleted atomic.Bool
	finPayDrop.Store(true)
	finRenewDrop.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b data
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&b)
		}
		switch r.URL.Path {
		case "/zjmf_api_login", "/api/v1/auth":
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"jwt": jwt}})
		case "/cart/add_to_shop":
			finAdds.Add(1)
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"pos": []int{0}}})
		case "/cart/settle":
			finSettles.Add(1)
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"invoice_id": 301}})
		case "/apply_credit":
			finPays.Add(1)
			if finPayDrop.Swap(false) {
				w.WriteHeader(http.StatusBadGateway)
				fmt.Fprintf(w, "<html>%s %s</html>", secret, jwt)
				return
			}
			json.NewEncoder(w).Encode(data{"status": 200})
		case "/host/list":
			if finPayDrop.Load() {
				json.NewEncoder(w).Encode(data{"status": 200, "data": data{"list": []any{}}})
				return
			}
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"list": []data{{"invoice_id": 301, "id": 401, "domainstatus": "Active", "nextduedate": 2000000000}}}})
		case "/host/details":
			due := 2000000000
			if finRenewed.Load() {
				due = 2100000000
			}
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"host_data": data{"domainstatus": "Active", "nextduedate": due}}})
		case "/host/renew":
			finRenews.Add(1)
			if b["billingcycles"] != "monthly" {
				t.Errorf("expected billingcycles=monthly, got %v", b)
			}
			if finRenewDrop.Swap(false) {
				finRenewed.Store(true)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"invoice_id": 302}})
		case "/console/v1/product/settle":
			v10Settles.Add(1)
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"order_id": 501, "status": "Unpaid"}})
		case "/console/v1/pay":
			v10Pays.Add(1)
			if b["gateway"] != "custom_gw" {
				t.Errorf("expected custom_gw, got %v", b["gateway"])
			}
			json.NewEncoder(w).Encode(data{"status": "success", "code": "Paid"})
		case "/console/v1/order/501":
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"status": "Paid", "hosts": []data{{"id": 601}}}})
		case "/console/v1/host/601":
			st := "Active"
			if v10HostDeleted.Load() {
				st = "Deleted"
			}
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"host": data{"status": st, "due_time": 2000000000}}})
		case "/console/v1/refund/host/601/refund":
			if v10Refund404.Load() {
				http.NotFound(w, r)
				return
			}
			if v10Refunds.Load() > 0 {
				json.NewEncoder(w).Encode(data{"status": 200, "data": data{"refund_record": data{"status": "Pending"}}})
				return
			}
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"refund_record": nil}})
		case "/console/v1/refund":
			v10Refunds.Add(1)
			if b["host_id"] != float64(601) || b["type"] != "Immediate" || b["security_verify_method"] != "operate_password" || b["security_verify_value"] != op {
				t.Errorf("unexpected v10 refund body: %v", b)
			}
			json.NewEncoder(w).Encode(data{"status": 200, "data": data{"id": 901}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	owner.do("admin/upstreams/endpoints", data{"id": "mf", "name": "魔方测试", "baseUrl": srv.URL, "status": "enabled", "allowLocal": true}, 200)
	finAcc := owner.do("admin/upstreams", data{
		"name": "财务账号", "pluginId": "mofang-finance", "status": "enabled", "endpointId": "mf",
		"username": "finuser", "apiSecret": secret, "apiMode": "legacy",
	}, 200)["id"].(string)
	v10Acc := owner.do("admin/upstreams", data{
		"name": "V10账号", "pluginId": "mofang-v10", "status": "enabled", "endpointId": "mf",
		"username": "v10user", "apiSecret": secret, "operatePassword": op, "gateway": "custom_gw",
	}, 200)["id"].(string)

	setupProd := func(sku, acc, rsku string) string {
		prod := owner.do("admin/products", data{"name": sku, "sku": sku, "optionsSchema": data{}}, 200)["id"].(string)
		owner.do("admin/mappings", data{"productId": prod, "accountId": acc, "remoteSku": rsku, "optionMap": data{}}, 200)
		owner.do("admin/prices", data{"productId": prod, "cycle": "month", "amountMinor": "1000", "renewMinor": "1000", "currency": "CNY"}, 200)
		owner.do("admin/products/status", data{"id": prod, "version": 1, "status": "published"}, 200)
		return prod
	}
	finProd := setupProd("MF-FIN", finAcc, "4")
	v10Prod := setupProd("MF-V10", v10Acc, "5")

	buyProd := func(prod, key string) {
		q := buyer.do("quotes", data{"productId": prod, "cycle": "month", "options": data{}}, 200)["quote"].(data)
		o := result(buyer.t, buyer.purchase("buy-"+key, data{"quoteId": q["id"]}), 200)["order"].(data)
		buyer.postKeyed(payPath, "pay-"+key, data{"id": o["id"], "version": 1}, 200)
	}
	buyProd(finProd, "fin1")
	buyProd(v10Prod, "v101")

	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	proxy := &platform.OutboundProxy{Environment: "demo", MaxTimeout: time.Minute}
	reg := upstream.NewRegistry()
	reg.Register(mofangfinance.PluginID, mofangfinance.New(mofang.PGLoader(db, vault, mofangfinance.PluginID), proxy))
	reg.Register(mofangv10.PluginID, mofangv10.New(mofang.PGLoader(db, vault, mofangv10.PluginID), proxy))
	outbox := platform.Worker{DB: db}
	worker := &services.Worker{DB: db, Registry: reg, Environment: "demo", Jitter: func(time.Duration) time.Duration { return 0 }}
	ctx := t.Context()

	if err := outbox.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	// First worker drain: finance pay gets 502 HTML -> checkpoint persisted at "paying"; V10 provision succeeds.
	if err := worker.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	var finCP string
	if err := db.QueryRow(`SELECT checkpoint::text FROM service_operations WHERE account_id=$1 AND action='provision'`, finAcc).Scan(&finCP); err != nil {
		t.Fatal(err)
	}
	var parsedCP mofang.Checkpoint
	if json.Unmarshal([]byte(finCP), &parsedCP) != nil || parsedCP.Step != "paying" || parsedCP.Order != "301" || len(parsedCP.Positions) != 1 || parsedCP.Positions[0] != 0 {
		t.Fatalf("unexpected persisted finance checkpoint: %s", finCP)
	}
	// Simulate worker restart (brand-new worker & adapters) and make operation immediately due.
	execTest(t, db, `UPDATE service_operations SET next_check_at=now()-interval '1 second' WHERE state IN ('pending','checking')`)
	reg2 := upstream.NewRegistry()
	reg2.Register(mofangfinance.PluginID, mofangfinance.New(mofang.PGLoader(db, vault, mofangfinance.PluginID), proxy))
	reg2.Register(mofangv10.PluginID, mofangv10.New(mofang.PGLoader(db, vault, mofangv10.PluginID), proxy))
	worker2 := &services.Worker{DB: db, Registry: reg2, Environment: "demo", Jitter: func(time.Duration) time.Duration { return 0 }}
	if err := worker2.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if finAdds.Load() != 1 || finSettles.Load() != 1 || finPays.Load() != 1 || v10Settles.Load() != 1 || v10Pays.Load() != 1 {
		t.Fatalf("duplicate upstream calls after restart: fin=%d/%d/%d v10=%d/%d", finAdds.Load(), finSettles.Load(), finPays.Load(), v10Settles.Load(), v10Pays.Load())
	}
	requireSQL(t, db, `SELECT count(*)=2 FROM services WHERE status='active' AND remote_id IN ('401','601')`)

	// Finance renew with interrupted POST /host/renew: checkpoint prevents duplicate renew and worker restart reconciles read-only.
	var finSvcID, finSvcNo string
	var finVer int64
	if err := db.QueryRow(`SELECT id,service_no,version FROM services WHERE account_id=$1`, finAcc).Scan(&finSvcID, &finSvcNo, &finVer); err != nil {
		t.Fatal(err)
	}
	renewOrder := buyer.postKeyed("services/renew", "fin-renew-order", data{"serviceId": finSvcID, "version": finVer, "cycle": "month"}, 200)["order"].(data)
	buyer.postKeyed(payPath, "fin-renew-pay", data{"id": renewOrder["id"], "version": 1}, 200)
	if err := outbox.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker2.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	requireSQL(t, db, `SELECT checkpoint->>'step'='renewing' FROM service_operations WHERE service_id='`+finSvcID+`' AND action='renew'`)
	execTest(t, db, `UPDATE service_operations SET next_check_at=now()-interval '1 second' WHERE service_id=$1 AND action='renew'`, finSvcID)
	if err := worker2.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if finRenews.Load() != 1 || finPays.Load() != 1 {
		t.Fatalf("renew replayed after checkpoint: renews=%d pays=%d", finRenews.Load(), finPays.Load())
	}
	requireSQL(t, db, `SELECT state='succeeded' FROM service_operations WHERE service_id='`+finSvcID+`' AND action='renew'`)

	// Finance admin terminate must be rejected as unsupported.
	if err := db.QueryRow(`SELECT version FROM services WHERE id=$1`, finSvcID).Scan(&finVer); err != nil {
		t.Fatal(err)
	}
	owner.fresh()
	if owner.postKeyed("admin/services/terminate", "fin-term", data{"serviceId": finSvcID, "version": finVer, "confirmNo": finSvcNo, "reason": "admin_terminate"}, 409)["error"] != "operation_unsupported" {
		t.Fatal("finance terminate should be rejected")
	}

	// V10 admin terminate when plugin returns 404 -> rejected with not_supported and service reverts to active.
	var v10SvcID, v10SvcNo string
	var v10Ver int64
	if err := db.QueryRow(`SELECT id,service_no,version FROM services WHERE account_id=$1`, v10Acc).Scan(&v10SvcID, &v10SvcNo, &v10Ver); err != nil {
		t.Fatal(err)
	}
	v10Refund404.Store(true)
	owner.postKeyed("admin/services/terminate", "v10-term-404", data{"serviceId": v10SvcID, "version": v10Ver, "confirmNo": v10SvcNo, "reason": "admin_terminate"}, 200)
	if err := worker2.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	requireSQL(t, db, `SELECT status='active' AND termination_intent_id IS NULL FROM services WHERE id='`+v10SvcID+`'`)
	requireSQL(t, db, `SELECT state='rejected' AND error_code='not_supported' FROM service_operations WHERE service_id='`+v10SvcID+`' AND action='terminate'`)

	// V10 admin terminate normal flow: submits refund request -> pending (service stays terminating, order stays paid/not refunded) -> upstream confirms Deleted -> local service becomes terminated.
	v10Refund404.Store(false)
	if err := db.QueryRow(`SELECT version FROM services WHERE id=$1`, v10SvcID).Scan(&v10Ver); err != nil {
		t.Fatal(err)
	}
	owner.fresh()
	owner.postKeyed("admin/services/terminate", "v10-term-ok", data{"serviceId": v10SvcID, "version": v10Ver, "confirmNo": v10SvcNo, "reason": "admin_terminate"}, 200)
	if err := worker2.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if v10Refunds.Load() != 1 {
		t.Fatalf("expected 1 refund request, got %d", v10Refunds.Load())
	}
	requireSQL(t, db, `SELECT status='terminating' FROM services WHERE id='`+v10SvcID+`'`)
	requireSQL(t, db, `SELECT count(*)=0 FROM orders WHERE pay_state='refunded'`)

	// Poll again while host still Active: still pending, no duplicate POST /refund.
	execTest(t, db, `UPDATE service_operations SET next_check_at=now()-interval '1 second' WHERE service_id=$1 AND action='terminate' AND state='pending'`, v10SvcID)
	if err := worker2.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if v10Refunds.Load() != 1 {
		t.Fatalf("duplicate refund request on poll: %d", v10Refunds.Load())
	}
	requireSQL(t, db, `SELECT status='terminating' FROM services WHERE id='`+v10SvcID+`'`)

	// Upstream confirms host Deleted -> local service becomes terminated.
	v10HostDeleted.Store(true)
	execTest(t, db, `UPDATE service_operations SET next_check_at=now()-interval '1 second' WHERE service_id=$1 AND action='terminate' AND state='pending'`, v10SvcID)
	if err := worker2.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	requireSQL(t, db, `SELECT status='terminated' FROM services WHERE id='`+v10SvcID+`'`)
	requireSQL(t, db, `SELECT count(*)=0 FROM orders WHERE pay_state='refunded'`)

	// Verify checkpoints, operation events, and audit logs contain zero secrets, JWTs, operate passwords, or raw upstream HTML.
	var dump string
	if err := db.QueryRow(`SELECT coalesce(string_agg(txt,' '),'') FROM (
		SELECT coalesce(checkpoint::text,'') || ' ' || safe_message || ' ' || request_payload::text AS txt FROM service_operations
		UNION ALL SELECT message || ' ' || evidence::text FROM service_operation_events
		UNION ALL SELECT metadata::text FROM audit_logs
	) t`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{secret, op, jwt, "<html>"} {
		if bytes.Contains([]byte(dump), []byte(sensitive)) {
			t.Fatalf("sensitive string %q leaked into database audit/checkpoint records", sensitive)
		}
	}
}
