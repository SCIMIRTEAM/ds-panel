package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/services"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/rest"
	"ds-panel/internal/upstream/resttest"
)

func drainREST(t *testing.T, db *sql.DB, vault install.Vault, env string) {
	t.Helper()
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	reg := upstream.NewRegistry()
	reg.Register(rest.PluginID, &rest.Adapter{
		Loader: rest.PGAccountLoader{DB: db, Vault: vault, Environment: env},
		Proxy:  &platform.OutboundProxy{Environment: env},
	})
	outbox := platform.Worker{DB: db}
	svcWorker := &services.Worker{
		DB:          db,
		Registry:    reg,
		Environment: env,
		Jitter:      func(time.Duration) time.Duration { return 0 },
	}
	ctx := t.Context()
	if err := outbox.Drain(ctx); err != nil {
		t.Fatalf("outbox drain failed: %v", err)
	}
	if err := svcWorker.Drain(ctx); err != nil {
		t.Fatalf("rest worker drain failed: %v", err)
	}
}

func TestGenericRESTProductionEndpointIsolationAndRBAC(t *testing.T) {
	prodOwner, prodDB := configuredSite(t, "production", false)
	prodOwner.fresh()

	// Production MUST block allowLocal=true and non-HTTPS endpoints at API and DB trigger layers.
	if prodOwner.do("admin/upstreams/endpoints", data{
		"id": "local-bad", "name": "Local", "baseUrl": "http://127.0.0.1:9999", "status": "enabled", "allowLocal": true,
	}, 403)["error"] != "local_endpoint_forbidden" {
		t.Fatal("production accepted allowLocal endpoint")
	}
	if prodOwner.do("admin/upstreams/endpoints", data{
		"id": "http-bad", "name": "Plain", "baseUrl": "http://api.example.invalid", "status": "enabled", "allowLocal": false,
	}, 403)["error"] != "local_endpoint_forbidden" {
		t.Fatal("production accepted plain HTTP endpoint")
	}
	for _, ssrfURL := range []string{"https://169.254.169.254", "https://10.0.0.1", "https://127.0.0.1", "https://localhost"} {
		if prodOwner.do("admin/upstreams/endpoints", data{
			"id": "ssrf-bad", "name": "Bad", "baseUrl": ssrfURL, "status": "enabled", "allowLocal": false,
		}, 422)["error"] != "endpoint_ssrf_blocked" {
			t.Fatalf("production accepted SSRF URL %s", ssrfURL)
		}
	}
	if _, err := prodDB.Exec(`INSERT INTO ds_panel.authorized_endpoints(id,name,base_url,status,allow_local) VALUES('trig-bad','x','http://127.0.0.1:9999','enabled',true)`); err == nil {
		t.Fatal("PostgreSQL trigger allowed local endpoint in production")
	}

	// Valid public HTTPS endpoint succeeds in production.
	prodOwner.do("admin/upstreams/endpoints", data{
		"id": "ep-prod-1", "name": "受控公网 REST", "baseUrl": "https://api.example.invalid", "status": "enabled", "allowLocal": false,
	}, 200)

	// Setting apiSecret on generic-rest requires recent reauth, encrypts into Vault, and NEVER leaks plaintext!
	secret := randomTestSecret(t)
	accID := prodOwner.do("admin/upstreams", data{
		"name": "正式 REST 账号", "pluginId": "generic-rest", "status": "enabled", "syncMinutes": 15,
		"endpointId": "ep-prod-1", "apiSecret": secret,
		"rest": data{"timeoutSeconds": 8, "authScheme": "bearer", "supportsResume": true, "supportsLookup": true, "regionMode": "mapped"},
	}, 200)["id"].(string)

	// Verify plaintext secret NEVER appears in upstream_accounts.config or GET admin/upstreams response!
	var cfgRaw string
	if err := prodDB.QueryRow("SELECT config::text FROM ds_panel.upstream_accounts WHERE id=$1", accID).Scan(&cfgRaw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cfgRaw, secret) {
		t.Fatal("plaintext secret persisted in upstream_accounts.config")
	}
	upRes := prodOwner.do("admin/upstreams", nil, 200)
	upBytes, _ := json.Marshal(upRes)
	if bytes.Contains(upBytes, []byte(secret)) {
		t.Fatal("plaintext secret leaked in GET admin/upstreams")
	}

	// RBAC check: operations/support/finance cannot create endpoints; support/finance cannot close operations!
	for _, role := range []string{"support", "operations", "finance"} {
		m := prodOwner.member("rest-rbac-" + role)
		prodOwner.do("admin/users/roles", data{"id": m.id, "roles": []string{role}}, 200)
		actor := m.another()
		actor.login()
		actor.fresh()
		actor.do("admin/upstreams/endpoints", data{
			"id": "ep-denied-" + role, "name": "Denied", "baseUrl": "https://api.example.invalid", "status": "enabled",
		}, 403)
		if role != "operations" {
			actor.do("admin/operations/close", data{
				"operationId": "11111111-1111-4111-8111-111111111111", "resolution": "confirmed_unexecuted",
				"reason": "test", "evidence": "test",
			}, 403)
		}
	}
}

func TestGenericRESTFullLifecycleFaultsAndManualCloseout(t *testing.T) {
	owner, db, vault := configuredSiteWithVault(t, "demo", true)
	buyer := owner.member("rest-buyer")
	finUser := owner.member("rest-fin")
	owner.do("admin/users/roles", data{"id": finUser.id, "roles": []string{"finance"}}, 200)
	fin := finUser.another()
	fin.login()
	fin.fresh()
	owner.fresh()

	// Start local programmable Generic REST contract test server.
	token := randomTestSecret(t)
	srv := resttest.New("Authorization", "Bearer "+token)
	defer srv.Close()

	// Register controlled local test endpoint (allowed in demo mode) + Generic REST account.
	owner.do("admin/upstreams/endpoints", data{
		"id": "ep-rest-local", "name": "本地契约 REST 服务", "baseUrl": srv.URL(), "status": "enabled", "allowLocal": true,
	}, 200)

	accID := owner.do("admin/upstreams", data{
		"name": "通用 REST 账号", "pluginId": "generic-rest", "status": "enabled", "syncMinutes": 15,
		"endpointId": "ep-rest-local", "apiSecret": token,
		"rest": data{
			"timeoutSeconds":      3,
			"authScheme":          "bearer",
			"supportsResume":      true,
			"supportsLookup":      true,
			"regionMode":          "fixed",
			"regionCode":          "ap-demo-1",
			"allowedOptionFields": []string{"cpu"},
			"cycleMap":            data{"month": "monthly", "quarter": "quarterly", "year": "annual"},
			"statusMap":           data{"running": "active", "paused": "suspended", "destroyed": "terminated"},
		},
	}, 200)["id"].(string)

	// Publish product mapped to Generic REST account.
	prodID := owner.do("admin/products", data{
		"name": "通用 REST 云主机", "sku": "REST-VM-1", "optionsSchema": data{"cpu": []string{"2c"}, "ignored": []string{"x"}},
	}, 200)["id"].(string)
	owner.do("admin/mappings", data{
		"productId": prodID, "accountId": accID, "remoteSku": "SKU-REST-2C", "optionMap": data{},
	}, 200)
	owner.do("admin/prices", data{
		"productId": prodID, "cycle": "month", "amountMinor": "3000", "renewMinor": "3000", "currency": "CNY",
	}, 200)
	owner.do("admin/products/status", data{"id": prodID, "version": 1, "status": "published"}, 200)

	// Fund buyer wallet via demo top-up.
	buyer.money(creditPath, "rest-fund", topup("20000"), 200)

	buyOrder := func(key string) data {
		q := buyer.do("quotes", data{"productId": prodID, "cycle": "month", "options": data{"cpu": "2c", "ignored": "x"}}, 200)["quote"].(data)
		o := result(t, buyer.purchase("rest-ord-"+key, data{"quoteId": q["id"]}), 200)["order"].(data)
		buyer.money(payPath, "rest-pay-"+key, data{"id": o["id"], "version": 1}, 200)
		return o
	}

	// 1. Async HTTP 202 provision -> remoteTaskId saved -> lookup converges to active + whitelist verified!
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeAsync, AsyncReadyAfter: 1, SupportsLookup: true, SupportsResume: true})
	ord1 := buyOrder("async1")
	drainREST(t, db, vault, "demo")

	// Verify op entered pending with remoteTaskId.
	var opState, taskID string
	if err := db.QueryRow("SELECT state,remote_task_id FROM ds_panel.service_operations WHERE order_item_id=$1", ord1["id"]).Scan(&opState, &taskID); err != nil {
		t.Fatal(err)
	}
	if opState != "pending" || taskID == "" {
		t.Fatalf("expected pending with remoteTaskId, got state=%s task=%s", opState, taskID)
	}
	// Verify strict whitelist: mapped cycle "monthly", fixed region "ap-demo-1", unlisted option "ignored" stripped!
	sent := srv.LastProvisionBody()
	if sent["cycle"] != "monthly" {
		t.Fatalf("cycleMap not applied: %+v", sent)
	}
	opts, _ := sent["options"].(map[string]any)
	if opts["cpu"] != "2c" || opts["region"] != "ap-demo-1" || opts["ignored"] != nil {
		t.Fatalf("whitelist option filtering failed: %+v", opts)
	}

	// Complete async op on test server and advance next_check_at -> worker looks up and succeeds!
	srv.CompleteAllPending()
	execTest(t, db, "UPDATE ds_panel.service_operations SET next_check_at=clock_timestamp() WHERE order_item_id=$1", ord1["id"])
	drainREST(t, db, vault, "demo")

	var svc1ID, svc1Status, svc1Remote string
	if err := db.QueryRow("SELECT id,status,coalesce(remote_id,'') FROM ds_panel.services WHERE origin_item_id=$1", ord1["id"]).Scan(&svc1ID, &svc1Status, &svc1Remote); err != nil {
		t.Fatal(err)
	}
	if svc1Status != "active" || !strings.HasPrefix(svc1Remote, "rest-vm-") {
		t.Fatalf("async REST provision did not converge: status=%s remote=%s", svc1Status, svc1Remote)
	}

	// 2. Unrecognized remote status on SyncStatus -> status='unknown' ("待核对"), preserves last_trusted_status='active'!
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeSync, UnknownStatus: true, RawUnknownStatus: "migrating_v99", SupportsLookup: true, SupportsResume: true})
	owner.do("admin/services/sync", data{"serviceId": svc1ID}, 200)
	drainREST(t, db, vault, "demo")
	var trusted, rawStatus string
	if err := db.QueryRow("SELECT status,last_trusted_status,raw_remote_status FROM ds_panel.services WHERE id=$1", svc1ID).Scan(&svc1Status, &trusted, &rawStatus); err != nil {
		t.Fatal(err)
	}
	if svc1Status != "unknown" || trusted != "active" || rawStatus != "migrating_v99" {
		t.Fatalf("unrecognized status mishandled: status=%s trusted=%s raw=%s", svc1Status, trusted, rawStatus)
	}

	// Recover back to active via sync.
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeSync, SupportsLookup: true, SupportsResume: true})
	owner.do("admin/services/sync", data{"serviceId": svc1ID}, 200)
	drainREST(t, db, vault, "demo")
	requireSQL(t, db, `SELECT status='active' FROM ds_panel.services WHERE id='`+svc1ID+`'`)

	// 3. HTTP 429 Rate Limit with Retry-After during renewal -> checking state with Retry-After honored!
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeRateLimited, RetryAfterSeconds: 20, SupportsLookup: true, SupportsResume: true})
	var svc1Ver int64
	_ = db.QueryRow("SELECT version FROM ds_panel.services WHERE id=$1", svc1ID).Scan(&svc1Ver)
	renOrd := buyer.money("services/renew", "ren-rl", data{"serviceId": svc1ID, "version": svc1Ver, "cycle": "month"}, 200)["order"].(data)
	buyer.money(payPath, "ren-pay-rl", data{"id": renOrd["id"], "version": 1}, 200)
	drainREST(t, db, vault, "demo")
	var rlState, rlErr string
	var nextCheck time.Time
	if err := db.QueryRow("SELECT state,error_code,next_check_at FROM ds_panel.service_operations WHERE order_item_id=$1", renOrd["id"]).Scan(&rlState, &rlErr, &nextCheck); err != nil {
		t.Fatal(err)
	}
	if rlState != "checking" || rlErr != "rate_limited" || time.Until(nextCheck) < 10*time.Second {
		t.Fatalf("rate limit backoff not respected: state=%s err=%s until=%v", rlState, rlErr, time.Until(nextCheck))
	}

	// Resolve that rate-limited renew via audited manual closeout:
	// First verify trying `verified_succeeded` BEFORE remote expiry extended MUST FAIL with 409 evidence_mismatch!
	var renOpID string
	_ = db.QueryRow("SELECT id FROM ds_panel.service_operations WHERE order_item_id=$1", renOrd["id"]).Scan(&renOpID)
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeSync, SupportsLookup: true, SupportsResume: true})
	if owner.do("admin/operations/close", data{
		"operationId": renOpID, "resolution": "verified_succeeded",
		"reason": "尝试无证据伪造成功", "evidence": "无",
	}, 409)["error"] != "evidence_mismatch" {
		t.Fatal("manual closeout fabricated renew success when remote expiry had not extended")
	}
	// Mark confirmed_unexecuted (valid because remote expiry did not extend) -> retry -> succeeds cleanly!
	owner.do("admin/operations/close", data{
		"operationId": renOpID, "resolution": "confirmed_unexecuted",
		"reason": "上游限流未落单", "evidence": "核实远端到期时间未延长",
	}, 200)
	owner.do("admin/operations/retry", data{
		"operationId": renOpID, "reason": "限流恢复后按原键重试", "evidence": "已确认未执行",
	}, 200)
	drainREST(t, db, vault, "demo")
	requireSQL(t, db, `SELECT state='succeeded' FROM ds_panel.service_operations WHERE id='`+renOpID+`'`)

	// 4. Missing remoteId + No-Lookup -> escalates directly to manual -> cannot fake success -> confirmed_unexecuted -> finance refund!
	owner.do("admin/upstreams", data{
		"id": accID, "version": 1, "name": "通用 REST 账号", "pluginId": "generic-rest", "status": "enabled", "syncMinutes": 15,
		"endpointId": "ep-rest-local",
		"rest": data{
			"timeoutSeconds": 3, "authScheme": "bearer", "supportsResume": true, "supportsLookup": false,
			"regionMode": "fixed", "regionCode": "ap-demo-1",
		},
	}, 200)
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeMissingRemoteID, SupportsLookup: false, SupportsResume: true})
	ord2 := buyOrder("missing-id")
	drainREST(t, db, vault, "demo")

	var op2ID, op2State, op2Err string
	if err := db.QueryRow("SELECT id,state,error_code FROM ds_panel.service_operations WHERE order_item_id=$1", ord2["id"]).Scan(&op2ID, &op2State, &op2Err); err != nil {
		t.Fatal(err)
	}
	if op2State != "manual" || op2Err != "invalid_evidence" {
		t.Fatalf("missing remoteId + no lookup must escalate to manual/invalid_evidence, got state=%s err=%s", op2State, op2Err)
	}
	// Cannot fake verified_succeeded on provision without remoteId!
	if owner.do("admin/operations/close", data{
		"operationId": op2ID, "resolution": "verified_succeeded", "reason": "fake", "evidence": "fake",
	}, 409)["error"] != "evidence_mismatch" {
		t.Fatal("manual closeout allowed faking provision success without remoteId")
	}
	// Close as confirmed_unexecuted -> ledger untouched until Finance executes audited ManualRefund!
	owner.do("admin/operations/close", data{
		"operationId": op2ID, "resolution": "confirmed_unexecuted",
		"reason": "上游 200 缺少远端 ID 且不支持对查", "evidence": "上游控制台核查无实例创建",
	}, 200)
	requireSQL(t, db, `SELECT pay_state='paid' AND delivery_state='failed' FROM ds_panel.orders WHERE id='`+ord2["id"].(string)+`'`)

	fin.money("admin/operations/refund", "rest-rf-ord2", data{
		"operationId": op2ID, "reason": "核实未交付触发全额退款", "evidence": "人工结案记录已确认未执行",
	}, 200)
	requireSQL(t, db, `SELECT pay_state='refunded' FROM ds_panel.orders WHERE id='`+ord2["id"].(string)+`'`)

	// Full ledger reconciliation MUST have zero discrepancies!
	diffs := fin.do(reconcilePath, data{}, 200)["report"].(data)["differences"].([]any)
	if len(diffs) != 0 {
		t.Fatalf("ledger reconciliation found differences: %+v", diffs)
	}
}
