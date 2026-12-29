package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/services"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
)

func newTestWorkers(db *sql.DB, env string) (platform.Worker, *services.Worker) {
	reg := upstream.NewRegistry()
	if env == "demo" {
		reg.Register("mock", mock.Adapter{DB: db})
	}
	return platform.Worker{DB: db}, &services.Worker{
		DB:          db,
		Registry:    reg,
		Environment: env,
		Jitter:      func(time.Duration) time.Duration { return 0 },
	}
}

func (b *browser) postKeyed(path, key string, body data, status int) data {
	b.t.Helper()
	return result(b.t, b.postMoney(path, key, body), status)
}

func setupMockProduct(owner *browser, mode string) (string, string) {
	acc := owner.do("admin/upstreams", data{
		"name": "演示上游", "pluginId": "mock", "status": "enabled", "syncMinutes": 15,
		"mock": data{"mode": mode, "delaySeconds": 5, "supportsResume": true, "supportsLookup": true},
	}, 200)["id"].(string)
	prod := owner.do("admin/products", data{
		"name": "云主机标准型", "sku": "VM-STD", "optionsSchema": data{"区域": []string{"一区", "二区"}},
	}, 200)["id"].(string)
	owner.do("admin/mappings", data{
		"productId": prod, "accountId": acc, "remoteSku": "CLOUD-STD", "optionMap": data{"区域": "region"},
	}, 200)
	owner.do("admin/prices", data{
		"productId": prod, "cycle": "month", "amountMinor": "3000", "renewMinor": "3500", "currency": "CNY",
	}, 200)
	owner.do("admin/products/status", data{"id": prod, "version": 1, "status": "published"}, 200)
	return acc, prod
}

func buyAndPay(buyer *browser, prod, key string) data {
	q := buyer.do("quotes", data{"productId": prod, "cycle": "month", "options": data{"区域": "一区"}}, 200)["quote"].(data)
	o := result(buyer.t, buyer.purchase("buy-"+key, data{"quoteId": q["id"]}), 200)["order"].(data)
	buyer.postKeyed(payPath, "pay-"+key, data{"id": o["id"], "version": 1}, 200)
	return o
}

func drainAll(t *testing.T, db *sql.DB, env string) {
	t.Helper()
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	outbox, svcWorker := newTestWorkers(db, env)
	ctx := t.Context()
	if err := outbox.Drain(ctx); err != nil {
		t.Fatalf("outbox drain failed: %v", err)
	}
	if err := svcWorker.Drain(ctx); err != nil {
		t.Fatalf("service worker drain failed: %v", err)
	}
}

func TestProductionRejectsMockAdapter(t *testing.T) {
	owner, db := configuredSite(t, "production", true)
	upstreams := owner.do("admin/upstreams", nil, 200)
	if upstreams["mockAllowed"] != false {
		t.Fatal("production exposed mockAllowed=true")
	}
	if owner.do("admin/upstreams", data{"name": "bad-mock", "pluginId": "mock", "status": "enabled"}, 403)["error"] != "mock_forbidden" {
		t.Fatal("production accepted mock upstream account")
	}
	placeholderID := owner.do("admin/upstreams", data{"name": "prod-placeholder", "status": "enabled"}, 200)["id"].(string)
	if owner.do("admin/upstreams", data{"id": placeholderID, "version": 1, "name": "prod-placeholder", "pluginId": "mock", "status": "enabled"}, 403)["error"] != "mock_forbidden" {
		t.Fatal("production allowed updating placeholder to mock")
	}
	if owner.do("admin/upstreams/mock", data{"accountId": placeholderID, "mode": "immediate"}, 403)["error"] != "mock_forbidden" {
		t.Fatal("production allowed mock control endpoint")
	}
	// Persistence-layer constraint must also reject direct DB writes.
	if _, err := db.Exec(`INSERT INTO ds_panel.upstream_accounts(name,plugin_id,status) VALUES('direct-mock','mock','enabled')`); err == nil {
		t.Fatal("database trigger did not block mock in production")
	}
	if _, err := db.Exec(`INSERT INTO ds_panel.mock_accounts(account_id) VALUES($1)`, placeholderID); err == nil {
		t.Fatal("database trigger did not block mock_accounts in production")
	}
}

func TestDisconnectReplaySingleInstanceAndSingleRenewal(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("buyer")
	buyer.postKeyed(creditPath, "fund-1", topup("50000"), 200)

	accID, prodID := setupMockProduct(owner, mock.ModeDisconnect)
	order := buyAndPay(buyer, prodID, "p1")

	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	outbox, svcWorker := newTestWorkers(db, "demo")
	ctx := t.Context()

	// Replay outbox delivery multiple times: still only one service and one operation.
	if err := outbox.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	execTest(t, db, "UPDATE jobs SET status='queued',run_at=now() WHERE subscriber='delivery'")
	if err := outbox.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	requireSQL(t, db, "SELECT (SELECT count(*) FROM services)=1 AND (SELECT count(*) FROM service_operations WHERE action='provision')=1")

	// First worker dispatch hits disconnect after mock accepted & persisted the instance.
	worked, err := svcWorker.ProcessOnce(ctx)
	if err != nil || !worked {
		t.Fatalf("initial provision dispatch failed: %v %v", worked, err)
	}
	requireSQL(t, db, `SELECT (SELECT state='checking' AND result_outcome='unknown' FROM service_operations WHERE action='provision')
 AND (SELECT delivery_state='uncertain' FROM orders WHERE id='`+order["id"].(string)+`')
 AND (SELECT count(*) FROM mock_instances)=1`)

	// Simulate process restart with a fresh Worker; lookup recovers the single instance.
	_, restarted := newTestWorkers(db, "demo")
	execTest(t, db, "UPDATE service_operations SET next_check_at=now() WHERE state='checking'")
	if worked, err = restarted.ProcessOnce(ctx); err != nil || !worked {
		t.Fatalf("post-restart lookup failed: %v %v", worked, err)
	}
	svcs := buyer.do("services", nil, 200)["services"].([]any)
	if len(svcs) != 1 {
		t.Fatalf("expected 1 service, got %d", len(svcs))
	}
	svc := svcs[0].(data)
	if svc["status"] != "active" || svc["remoteId"] == "" {
		t.Fatalf("expected active service with remoteId, got %+v", svc)
	}
	origExp, err := time.Parse(time.RFC3339Nano, svc["expiresAt"].(string))
	if err != nil {
		t.Fatal(err)
	}

	// Advance mock virtual clock by 10 days, offline the product (existing service
	// must still be renewable!), then renew under disconnect mode.
	owner.do("admin/upstreams/mock", data{"accountId": accID, "advanceSeconds": 10 * 86400}, 200)
	owner.do("admin/products/status", data{"id": prodID, "version": 2, "status": "offline"}, 200)

	renewOrder := buyer.postKeyed("services/renew", "ren-1", data{
		"serviceId": svc["id"], "version": svc["version"], "cycle": "month",
	}, 200)["order"].(data)
	// Replaying with the same idempotency key returns the same renewal order.
	renewReplay := buyer.postKeyed("services/renew", "ren-1", data{
		"serviceId": svc["id"], "version": svc["version"], "cycle": "month",
	}, 200)["order"].(data)
	if renewOrder["id"] != renewReplay["id"] {
		t.Fatal("duplicate renew order created on idempotent replay")
	}
	buyer.postKeyed(payPath, "pay-ren-1", data{"id": renewOrder["id"], "version": 1}, 200)

	if err := outbox.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	// First renew dispatch triggers disconnect after mock extends expiry ONCE.
	if worked, err := restarted.ProcessOnce(ctx); err != nil || !worked {
		t.Fatalf("renew dispatch failed: %v %v", worked, err)
	}
	var rState, rOutcome, rErr, rMsg string
	if err := db.QueryRow("SELECT state,result_outcome,error_code,safe_message FROM service_operations WHERE action='renew'").Scan(&rState, &rOutcome, &rErr, &rMsg); err != nil {
		t.Fatalf("missing renew operation: %v", err)
	}
	if rState != "checking" {
		t.Fatalf("expected renew state=checking, got state=%q outcome=%q err=%q msg=%q", rState, rOutcome, rErr, rMsg)
	}

	// Simulate lease crash takeover on top of restart: lookup reconciles without extending twice!
	_, thirdWorker := newTestWorkers(db, "demo")
	execTest(t, db, "UPDATE service_operations SET next_check_at=now() WHERE action='renew'")
	if worked, err := thirdWorker.ProcessOnce(ctx); err != nil || !worked {
		t.Fatalf("renew lookup recovery failed: %v %v", worked, err)
	}
	after := buyer.do("services?id="+svc["id"].(string), nil, 200)["services"].([]any)[0].(data)
	newExp, _ := time.Parse(time.RFC3339Nano, after["expiresAt"].(string))
	wantExp := upstream.AddCycle(origExp, "month", 1)
	if !newExp.Equal(wantExp) {
		t.Fatalf("renewal expiry mismatch (double-extended?): got %v, want %v", newExp, wantExp)
	}
	requireSQL(t, db, "SELECT (SELECT count(*) FROM mock_instances)=1 AND (SELECT count(*) FROM services)=1")

	// Ledger reconciliation must report zero discrepancies including renew orders!
	report := owner.do(reconcilePath, data{}, 200)["report"].(data)["differences"].([]any)
	if len(report) != 0 {
		t.Fatalf("reconciliation found discrepancies after renew: %+v", report)
	}
}

func TestRiskSuspendResumePolicyAndCapabilities(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("risk-user")
	buyer.postKeyed(creditPath, "fund", topup("50000"), 200)
	accID, prodID := setupMockProduct(owner, mock.ModeImmediate)
	buyAndPay(buyer, prodID, "r1")
	drainAll(t, db, "demo")

	svc := buyer.do("services", nil, 200)["services"].([]any)[0].(data)
	svcID := svc["id"].(string)

	// Admin suspends for risk_control.
	owner.postKeyed("admin/services/suspend", "susp-risk", data{
		"serviceId": svcID, "version": svc["version"], "reason": "risk_control",
	}, 200)
	drainAll(t, db, "demo")

	svc = buyer.do("services?id="+svcID, nil, 200)["services"].([]any)[0].(data)
	if svc["status"] != "suspended" || svc["suspendReason"] != "risk_control" {
		t.Fatalf("expected risk_control suspended, got %+v", svc)
	}
	// User self-resume is blocked.
	if buyer.postKeyed("services/resume", "u-res", data{"serviceId": svcID, "version": svc["version"]}, 409)["error"] != "risk_suspend_locked" {
		t.Fatal("user allowed to self-resume risk_control service")
	}
	// Admin resume with payment_received is also blocked.
	if owner.postKeyed("admin/services/resume", "a-res-wrong", data{"serviceId": svcID, "version": svc["version"], "reason": "payment_received"}, 409)["error"] != "risk_suspend_locked" {
		t.Fatal("admin allowed to resume risk_control with payment_received")
	}

	// Renewing a risk-suspended instance extends expiry but NEVER auto-unseals it!
	ren := buyer.postKeyed("services/renew", "ren-risk", data{"serviceId": svcID, "version": svc["version"], "cycle": "month"}, 200)["order"].(data)
	buyer.postKeyed(payPath, "pay-ren-risk", data{"id": ren["id"], "version": 1}, 200)
	drainAll(t, db, "demo")
	svc = buyer.do("services?id="+svcID, nil, 200)["services"].([]any)[0].(data)
	if svc["status"] != "suspended" || svc["suspendReason"] != "risk_control" {
		t.Fatalf("risk_control service was auto-unsealed by renewal: %+v", svc)
	}

	// Disable resume capability on mock -> resume returns resume_not_supported without creating new instance.
	owner.do("admin/upstreams/mock", data{"accountId": accID, "supportsResume": false}, 200)
	if owner.postKeyed("admin/services/resume", "a-res-nosup", data{"serviceId": svcID, "version": svc["version"], "reason": "risk_cleared"}, 409)["error"] != "resume_not_supported" {
		t.Fatal("expected resume_not_supported")
	}
	requireSQL(t, db, "SELECT (SELECT count(*) FROM services)=1 AND (SELECT count(*) FROM mock_instances)=1")

	// Re-enable resume capability -> admin resumes with risk_cleared -> becomes active.
	owner.do("admin/upstreams/mock", data{"accountId": accID, "supportsResume": true}, 200)
	owner.postKeyed("admin/services/resume", "a-res-ok", data{"serviceId": svcID, "version": svc["version"], "reason": "risk_cleared"}, 200)
	drainAll(t, db, "demo")
	svc = buyer.do("services?id="+svcID, nil, 200)["services"].([]any)[0].(data)
	if svc["status"] != "active" || svc["suspendReason"] != nil {
		t.Fatalf("expected active after risk_cleared resume, got %+v", svc)
	}

	// Contrast: overdue suspension DOES auto-resume after paid renewal.
	owner.postKeyed("admin/services/suspend", "susp-overdue", data{
		"serviceId": svcID, "version": svc["version"], "reason": "overdue",
	}, 200)
	drainAll(t, db, "demo")
	svc = buyer.do("services?id="+svcID, nil, 200)["services"].([]any)[0].(data)
	ren2 := buyer.postKeyed("services/renew", "ren-overdue", data{"serviceId": svcID, "version": svc["version"], "cycle": "month"}, 200)["order"].(data)
	buyer.postKeyed(payPath, "pay-ren-overdue", data{"id": ren2["id"], "version": 1}, 200)
	drainAll(t, db, "demo")
	// Drain once more to execute the auto-queued resume op.
	drainAll(t, db, "demo")
	svc = buyer.do("services?id="+svcID, nil, 200)["services"].([]any)[0].(data)
	if svc["status"] != "active" {
		t.Fatalf("expected overdue service to auto-resume after paid renewal, got %+v", svc)
	}
}

func TestTerminationBlocksRenewAndOutOfOrderSyncNeverRevives(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("term-user")
	buyer.postKeyed(creditPath, "fund", topup("50000"), 200)
	accID, prodID := setupMockProduct(owner, mock.ModeImmediate)
	buyAndPay(buyer, prodID, "t1")
	buyAndPay(buyer, prodID, "t2")
	drainAll(t, db, "demo")

	svcs := buyer.do("services", nil, 200)["services"].([]any)
	svc1 := svcs[0].(data)
	svc2 := svcs[1].(data)
	svc1ID, svc1No := svc1["id"].(string), svc1["serviceNo"].(string)

	// Switch mock to out_of_order so termination captures a stale active snapshot.
	owner.do("admin/upstreams/mock", data{"accountId": accID, "mode": mock.ModeOutOfOrder}, 200)

	// Create an unpaid renew order before termination request to verify balance payment is ALSO blocked.
	preRenew := buyer.postKeyed("services/renew", "pre-ren", data{"serviceId": svc1ID, "version": svc1["version"], "cycle": "month"}, 200)["order"].(data)

	// Termination request requires reauth and exact confirmNo.
	if buyer.do("services/terminate-request", data{"serviceId": svc1ID, "version": svc1["version"], "confirmNo": svc1No, "reason": "customer_request"}, 403)["error"] != "reauth_required" {
		t.Fatal("terminate-request did not require reauth")
	}
	buyer.fresh()
	if buyer.do("services/terminate-request", data{"serviceId": svc1ID, "version": svc1["version"], "confirmNo": "WRONG", "reason": "customer_request"}, 422)["error"] != "confirm_mismatch" {
		t.Fatal("terminate-request accepted wrong confirmNo")
	}
	buyer.do("services/terminate-request", data{"serviceId": svc1ID, "version": svc1["version"], "confirmNo": svc1No, "reason": "customer_request"}, 200)

	// Renew creation AND payment of prior renew order are both blocked during terminating!
	svc1 = buyer.do("services?id="+svc1ID, nil, 200)["services"].([]any)[0].(data)
	if buyer.postKeyed("services/renew", "blocked-ren", data{"serviceId": svc1ID, "version": svc1["version"], "cycle": "month"}, 409)["error"] != "service_terminating" {
		t.Fatal("new renewal allowed during terminating")
	}
	if buyer.postKeyed(payPath, "blocked-pay-ren", data{"id": preRenew["id"], "version": 1}, 409)["error"] != "service_terminating" {
		t.Fatal("paying pre-existing renew order allowed during terminating")
	}

	// Admin executes termination (requires reauth + double confirmation).
	execTest(t, db, "UPDATE ds_panel.sessions SET reauthenticated_at=now()-interval '10 minutes' WHERE user_id=$1", owner.id)
	if owner.postKeyed("admin/services/terminate", "term-1", data{"serviceId": svc1ID, "version": svc1["version"], "confirmNo": svc1No, "reason": "customer_request"}, 403)["error"] != "reauth_required" {
		t.Fatal("admin terminate did not require reauth")
	}
	owner.fresh()
	owner.postKeyed("admin/services/terminate", "term-1", data{"serviceId": svc1ID, "version": svc1["version"], "confirmNo": svc1No, "reason": "customer_request"}, 200)
	drainAll(t, db, "demo")

	svc1 = buyer.do("services?id="+svc1ID, nil, 200)["services"].([]any)[0].(data)
	if svc1["status"] != "terminated" {
		t.Fatalf("expected terminated, got %+v", svc1)
	}

	// Inject a sync job for the terminated service; mock emits the stale active snapshot (older revision).
	execTest(t, db, `INSERT INTO ds_panel.service_sync_queue(service_id,account_id,run_at,requested_manual)
 VALUES($1,$2,now(),true) ON CONFLICT(service_id) DO UPDATE SET run_at=now()`, svc1ID, accID)
	drainAll(t, db, "demo")
	svc1 = buyer.do("services?id="+svc1ID, nil, 200)["services"].([]any)[0].(data)
	if svc1["status"] != "terminated" {
		t.Fatalf("out-of-order sync revived terminated service: %+v", svc1)
	}
	// DB trigger also prevents reviving terminated service directly.
	if _, err := db.Exec("UPDATE ds_panel.services SET status='active' WHERE id=$1", svc1ID); err == nil {
		t.Fatal("DB trigger allowed reviving terminated service")
	}

	// Unknown remote status on svc2 displays unknown + preserves lastTrustedStatus='active' (never terminates/refunds).
	svc2ID := svc2["id"].(string)
	owner.do("admin/upstreams/mock", data{"accountId": accID, "mode": mock.ModeImmediate, "unknownStatus": true}, 200)
	buyer.do("services/sync", data{"serviceId": svc2ID}, 200)
	drainAll(t, db, "demo")
	svc2 = buyer.do("services?id="+svc2ID, nil, 200)["services"].([]any)[0].(data)
	if svc2["status"] != "unknown" || svc2["lastTrustedStatus"] != "active" || svc2["rawRemoteStatus"] != "remote_unrecognized_state" {
		t.Fatalf("unexpected unknown status representation: %+v", svc2)
	}

	// Single not_found observation does NOT mark instance terminated.
	owner.do("admin/upstreams/mock", data{"accountId": accID, "unknownStatus": false}, 200)
	execTest(t, db, "DELETE FROM ds_panel.mock_instances WHERE account_id=$1 AND remote_id=$2", accID, svc2["remoteId"])
	buyer.do("services/sync", data{"serviceId": svc2ID}, 200)
	drainAll(t, db, "demo")
	svc2 = buyer.do("services?id="+svc2ID, nil, 200)["services"].([]any)[0].(data)
	if svc2["status"] != "unknown" || svc2["lastTrustedStatus"] != "active" {
		t.Fatalf("single not_found falsely terminated service: %+v", svc2)
	}
}

func TestManualInterventionRBACAndCSRF(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("buyer")
	other := owner.member("other")
	buyer.postKeyed(creditPath, "fund", topup("50000"), 200)

	// Start in quota_exceeded mode -> 2 orders fail provision cleanly.
	accID, prodID := setupMockProduct(owner, mock.ModeQuotaExceeded)
	buyAndPay(buyer, prodID, "m1")
	buyAndPay(buyer, prodID, "m2")
	drainAll(t, db, "demo")

	ops := owner.do("admin/operations?manual=true", nil, 200)["operations"].([]any)
	if len(ops) != 2 {
		t.Fatalf("expected 2 rejected operations in manual queue, got %d", len(ops))
	}
	op1 := ops[0].(data)
	op2 := ops[1].(data)

	// DB immutability trigger protects request_key & frozen request_payload.
	if _, err := db.Exec("UPDATE ds_panel.service_operations SET request_key='tampered' WHERE id=$1", op1["id"]); err == nil {
		t.Fatal("service_operations request_key was mutable")
	}

	// Switch mock to immediate; retry op1 reusing the EXACT same operationId and requestKey!
	owner.do("admin/upstreams/mock", data{"accountId": accID, "mode": mock.ModeImmediate}, 200)
	owner.fresh()
	owner.do("admin/operations/retry", data{
		"operationId": op1["id"], "reason": "quota_restored", "evidence": "verified rejected in upstream logs",
	}, 200)
	drainAll(t, db, "demo")
	op1After := owner.do("admin/operations?id="+op1["id"].(string), nil, 200)["operations"].([]any)[0].(data)
	if op1After["state"] != "succeeded" || op1After["requestKey"] != op1["requestKey"] {
		t.Fatalf("manual retry failed or altered key: %+v", op1After)
	}
	linkedRemote := op1After["remoteId"].(string)

	// Role separation & ownership checks:
	// 1. Cross-user access denied.
	other.do("services?id="+op1["serviceId"].(string), nil, 404)
	other.do("services/sync", data{"serviceId": op1["serviceId"]}, 404)
	// 2. Missing CSRF rejected.
	noCSRF := *owner
	noCSRF.csrf = ""
	if noCSRF.postMoney("admin/operations/retry", "", data{"operationId": op2["id"], "reason": "x", "evidence": "y"}).Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	// 3. Support cannot view or mutate services/upstreams/operations.
	owner.do("admin/users/roles", data{"id": other.id, "roles": []string{"support"}}, 200)
	support := other.another()
	support.login()
	support.do("admin/services", nil, 403)
	support.do("admin/operations", nil, 403)
	support.do("admin/upstreams", nil, 403)
	// 4. Operations cannot refund, but Finance CAN refund (and cannot retry/suspend/manage upstreams).
	owner.do("admin/users/roles", data{"id": other.id, "roles": []string{"operations"}}, 200)
	opsStaff := other.another()
	opsStaff.login()
	opsStaff.fresh()
	opsStaff.postKeyed("admin/operations/refund", "ops-no-refund", data{"operationId": op2["id"], "reason": "x", "evidence": "y"}, 403)

	owner.do("admin/users/roles", data{"id": other.id, "roles": []string{"finance"}}, 200)
	finStaff := other.another()
	finStaff.login()
	finStaff.fresh()
	finStaff.do("admin/operations", nil, 200)
	finStaff.do("admin/upstreams", nil, 403)
	finStaff.do("admin/operations/retry", data{"operationId": op2["id"], "reason": "x", "evidence": "y"}, 403)
	// Finance refunds op2!
	finStaff.postKeyed("admin/operations/refund", "fin-refund-2", data{
		"operationId": op2["id"], "reason": "confirmed_unexecuted", "evidence": "upstream rejected due to quota",
	}, 200)
	// Mutual exclusion: retrying after refund MUST be rejected!
	if owner.do("admin/operations/retry", data{"operationId": op2["id"], "reason": "late", "evidence": "try"}, 409)["error"] != "retry_not_allowed" {
		t.Fatal("allowed retry after refund")
	}

	// 5. Escalation on unsupported lookup + manual link_resource verifying existence & uniqueness!
	owner.do("admin/upstreams/mock", data{"accountId": accID, "mode": mock.ModeDisconnect, "supportsLookup": false}, 200)
	buyAndPay(buyer, prodID, "m3")
	drainAll(t, db, "demo")
	op3List := owner.do("admin/operations?state=manual", nil, 200)["operations"].([]any)
	if len(op3List) != 1 {
		t.Fatalf("expected 1 escalated manual op, got %d", len(op3List))
	}
	op3 := op3List[0].(data)
	var orphanRemote string
	if err := db.QueryRow("SELECT remote_id FROM ds_panel.mock_instances WHERE service_ref=$1", op3["serviceId"]).Scan(&orphanRemote); err != nil {
		t.Fatal(err)
	}
	owner.fresh()
	// Linking non-existent remote ID is rejected.
	if owner.do("admin/operations/link", data{"operationId": op3["id"], "remoteId": "does-not-exist", "reason": "check", "evidence": "ev"}, 409)["error"] != "remote_not_found" {
		t.Fatal("accepted non-existent remoteId in manual link")
	}
	// Linking an already-linked remote ID is rejected (uniqueness!).
	if owner.do("admin/operations/link", data{"operationId": op3["id"], "remoteId": linkedRemote, "reason": "dup", "evidence": "ev"}, 409)["error"] != "remote_already_linked" {
		t.Fatal("accepted duplicate remoteId in manual link")
	}
	// Linking the real verified remote ID succeeds and records intervention + audit!
	owner.do("admin/operations/link", data{"operationId": op3["id"], "remoteId": orphanRemote, "reason": "verified_in_console", "evidence": "ticket-77"}, 200)
	op3After := owner.do("admin/operations?id="+op3["id"].(string), nil, 200)["operations"].([]any)[0].(data)
	if op3After["state"] != "succeeded" || op3After["remoteId"] != orphanRemote {
		t.Fatalf("manual link did not complete operation: %+v", op3After)
	}
	if len(op3After["interventions"].([]any)) != 1 {
		t.Fatal("missing manual intervention record")
	}
	// Also test manual lookup endpoint on a delayed op.
	owner.do("admin/upstreams/mock", data{"accountId": accID, "mode": mock.ModeDelayed, "delaySeconds": 30, "supportsLookup": true}, 200)
	buyAndPay(buyer, prodID, "m4")
	drainAll(t, db, "demo")
	pendingOps := owner.do("admin/operations?state=pending", nil, 200)["operations"].([]any)
	if len(pendingOps) != 1 {
		t.Fatalf("expected 1 pending op, got %d", len(pendingOps))
	}
	owner.do("admin/upstreams/mock", data{"accountId": accID, "advanceSeconds": 40}, 200)
	owner.do("admin/operations/lookup", data{"operationId": pendingOps[0].(data)["id"], "reason": "manual_check", "evidence": "checked clock"}, 200)
	op4After := owner.do("admin/operations?id="+pendingOps[0].(data)["id"].(string), nil, 200)["operations"].([]any)[0].(data)
	if op4After["state"] != "succeeded" {
		t.Fatalf("manual lookup did not reconcile completed delayed op: %+v", op4After)
	}
	_ = context.Background()
	_ = json.Marshal
	_ = (*httptest.ResponseRecorder)(nil)
}
