package httpapi

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"ds-panel/internal/payments"
)

func randomTestSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func sendMachineCallback(t *testing.T, h http.Handler, channelID string, secret []byte, ts time.Time, payload map[string]any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	tsH, sigH := payments.SignDemoCallback(secret, ts, raw)
	r := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/v1/payments/callback/"+channelID, bytes.NewReader(raw))
	r.Host = "127.0.0.1:8080"
	r.RemoteAddr = "127.0.0.1:43210"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-DS-Timestamp", tsH)
	r.Header.Set("X-DS-Signature", sigH)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	return call(h, r)
}

func sendRawMachineCallback(t *testing.T, h http.Handler, channelID string, raw []byte, tsH, sigH string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/v1/payments/callback/"+channelID, bytes.NewReader(raw))
	r.Host = "127.0.0.1:8080"
	r.RemoteAddr = "127.0.0.1:43210"
	r.Header.Set("Content-Type", "application/json")
	if tsH != "" {
		r.Header.Set("X-DS-Timestamp", tsH)
	}
	if sigH != "" {
		r.Header.Set("X-DS-Signature", sigH)
	}
	return call(h, r)
}

func setupProductAndOrder(owner, buyer *browser, key, amount string) (productID string, order data) {
	if productID == "" {
		productID = owner.do("admin/products", data{"name": "云主机标准版", "sku": "PAY-STD-" + key, "optionsSchema": data{}}, 200)["id"].(string)
		acct := owner.do("admin/upstreams", data{"name": "Mock 上游-" + key, "pluginId": "mock", "status": "enabled", "syncMinutes": 15}, 200)["id"].(string)
		owner.do("admin/mappings", data{"productId": productID, "accountId": acct, "remoteSku": "SKU-1", "optionMap": data{}}, 200)
		owner.do("admin/prices", data{"productId": productID, "cycle": "month", "amountMinor": amount, "renewMinor": amount, "currency": "CNY"}, 200)
		owner.do("admin/products/status", data{"id": productID, "version": 1, "status": "published"}, 200)
	}
	quote := buyer.do("quotes", data{"productId": productID, "cycle": "month", "options": data{}}, 200)["quote"].(data)
	order = result(buyer.t, buyer.purchase("ord-"+key, data{"quoteId": quote["id"]}), 200)["order"].(data)
	return productID, order
}

func newOrderForProduct(buyer *browser, productID, key string) data {
	quote := buyer.do("quotes", data{"productId": productID, "cycle": "month", "options": data{}}, 200)["quote"].(data)
	return result(buyer.t, buyer.purchase("ord-"+key, data{"quoteId": quote["id"]}), 200)["order"].(data)
}

func TestPaymentProductionGateAndRBAC(t *testing.T) {
	// 1. Production blocks demo-checkout at API AND PostgreSQL trigger levels.
	prodOwner, prodDB := configuredSite(t, "production", false)
	prodOwner.fresh()
	if prodOwner.do("auth/session", nil, 200)["demoPaymentAllowed"] != false {
		t.Fatal("production exposed demoPaymentAllowed=true")
	}
	secret := randomTestSecret(t)
	if prodOwner.do("admin/payments/channels", data{
		"pluginId": "demo-checkout", "accountRef": "demo-prod-1", "name": "非法演示渠道",
		"status": "enabled", "signingSecret": secret,
	}, 403)["error"] != "demo_payment_forbidden" {
		t.Fatal("production accepted demo-checkout via API")
	}
	if _, err := prodDB.Exec(`INSERT INTO ds_panel.payment_channels(plugin_id,account_ref,name,status) VALUES('demo-checkout','prod-bypass','x','enabled')`); err == nil {
		t.Fatal("PostgreSQL trigger allowed demo-checkout channel in production")
	}
	if prodOwner.do("payments/demo/simulate", data{"attemptRef": "PA1", "scenario": "paid"}, 403)["error"] != "demo_payment_forbidden" {
		t.Fatal("production allowed demo simulator")
	}

	// 2. Demo RBAC: support/operations/admin/user blocked; finance reads/queries/refunds but cannot manage channels; owner manages channels.
	owner, _ := configuredSite(t, "demo", false)
	owner.fresh()
	chResp := owner.do("admin/payments/channels", data{
		"pluginId": "demo-checkout", "accountRef": "demo-acct-rbac", "name": "演示收银台",
		"status": "enabled", "signingSecret": secret,
	}, 200)["channel"].(data)
	chID := chResp["id"].(string)
	if chResp["secretConfigured"] != true {
		t.Fatal("secret not recorded as configured")
	}
	rawCh, _ := json.Marshal(chResp)
	if bytes.Contains(rawCh, []byte(secret)) {
		t.Fatal("plaintext signing secret leaked in channel response")
	}

	for _, role := range []string{"user", "support", "operations", "admin", "finance"} {
		m := owner.member("rbac-" + role)
		if role != "user" {
			owner.do("admin/users/roles", data{"id": m.id, "roles": []string{role}}, 200)
		}
		actor := m.another()
		actor.login()
		actor.fresh()
		if role != "finance" {
			actor.do("admin/payments", nil, 403)
			actor.do("admin/payments/channels", data{"pluginId": "demo-checkout", "accountRef": "x-" + role, "name": "x", "status": "disabled"}, 403)
			actor.do("admin/payments/query", data{"paymentId": "11111111-1111-4111-8111-111111111111"}, 403)
			actor.money("admin/payments/refund", "rk-"+role, data{"paymentId": "11111111-1111-4111-8111-111111111111", "reason": "duplicate"}, 403)
		} else {
			// Finance can audit payments, cannot manage channel secrets!
			if actor.do("admin/payments", nil, 200)["canManageChannels"] != false {
				t.Fatal("finance should not have canManageChannels")
			}
			actor.do("admin/payments/channels", data{"pluginId": "demo-checkout", "accountRef": "fin-try", "name": "x", "status": "disabled"}, 403)
		}
	}

	// 3. Machine callback security checks: rejects session cookies, invalid HMAC, expired timestamp, wrong accountRef.
	now := time.Now().UTC()
	validPayload := map[string]any{
		"eventKind": "payment", "eventKey": "sec-ev-1", "accountRef": "demo-acct-rbac",
		"attemptRef": "PA_NONEXISTENT", "providerTxn": "TXN-SEC-1", "amountMinor": "1000", "currency": "CNY", "status": "paid",
	}
	// Session cookie MUST be rejected on machine callback endpoint.
	if result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, validPayload, owner.cookie), 403)["error"] != "session_not_allowed" {
		t.Fatal("machine callback accepted browser session cookie")
	}
	// Invalid HMAC MUST be rejected with 401.
	if result(t, sendMachineCallback(t, owner.h, chID, []byte(randomTestSecret(t)), now, validPayload, nil), 401)["error"] != "callback_signature_invalid" {
		t.Fatal("invalid signature accepted")
	}
	// Expired timestamp (>5m) MUST be rejected with 401.
	if result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now.Add(-10*time.Minute), validPayload, nil), 401)["error"] != "callback_expired" {
		t.Fatal("expired callback accepted")
	}
	// Wrong accountRef MUST be rejected with 422.
	badAcct := map[string]any{
		"eventKind": "payment", "eventKey": "sec-ev-acct", "accountRef": "wrong-merchant",
		"attemptRef": "PA_NONEXISTENT", "providerTxn": "TXN-SEC-2", "amountMinor": "1000", "currency": "CNY", "status": "paid",
	}
	if result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, badAcct, nil), 422)["error"] != "account_mismatch" {
		t.Fatal("mismatched accountRef accepted")
	}
}

func TestPaymentCallbackDedupMismatchLateSecondPaymentAndActiveQuery(t *testing.T) {
	owner, db := configuredSite(t, "demo", false)
	buyer := owner.member("buyer-pay")
	finUser := owner.member("fin-pay")
	owner.do("admin/users/roles", data{"id": finUser.id, "roles": []string{"finance"}}, 200)
	fin := finUser.another()
	fin.login()
	fin.fresh()
	owner.fresh()

	secret := randomTestSecret(t)
	chID := owner.do("admin/payments/channels", data{
		"pluginId": "demo-checkout", "accountRef": "merchant-demo-01", "name": "演示收银台",
		"status": "enabled", "signingSecret": secret, "config": data{"refundMode": "immediate"},
	}, 200)["channel"].(data)["id"].(string)

	productID, ord1 := setupProductAndOrder(owner, buyer, "p1", "8000")
	ord1ID := ord1["id"].(string)

	// (a) Normal checkout + callback + duplicate event_key + payload conflict + same provider_txn.
	pay1 := buyer.money("orders/checkout", "chk-1", data{"orderId": ord1ID, "version": 1, "channelId": chID}, 200)["payment"].(data)
	att1 := pay1["attemptRef"].(string)
	now := time.Now().UTC()

	raw1, _ := json.Marshal(map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord1-a", "accountRef": "merchant-demo-01",
		"attemptRef": att1, "providerTxn": "DTXN-ORD1-A", "amountMinor": "8000", "currency": "CNY", "status": "paid",
	})
	ts1, sig1 := payments.SignDemoCallback([]byte(secret), now, raw1)
	cb1 := result(t, sendRawMachineCallback(t, owner.h, chID, raw1, ts1, sig1), 200)["outcome"].(data)
	if cb1["result"] != "settled" || cb1["replay"] != false {
		t.Fatalf("expected settled first callback, got %+v", cb1)
	}
	drainAll(t, db, "demo")
	requireSQL(t, db, `SELECT count(*)=1 FROM ds_panel.services`)

	// Exact duplicate callback (same eventKey + same raw body -> idempotent replay).
	cb1Dup := result(t, sendRawMachineCallback(t, owner.h, chID, raw1, ts1, sig1), 200)["outcome"].(data)
	if cb1Dup["result"] != "settled" || cb1Dup["replay"] != true {
		t.Fatalf("expected idempotent replay, got %+v", cb1Dup)
	}
	// Same eventKey with tampered/different payload digest -> 409 event_payload_conflict!
	rawConflict, _ := json.Marshal(map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord1-a", "accountRef": "merchant-demo-01",
		"attemptRef": att1, "providerTxn": "DTXN-ORD1-A", "amountMinor": "8001", "currency": "CNY", "status": "paid",
	})
	tsC, sigC := payments.SignDemoCallback([]byte(secret), now, rawConflict)
	if result(t, sendRawMachineCallback(t, owner.h, chID, rawConflict, tsC, sigC), 409)["error"] != "event_payload_conflict" {
		t.Fatal("same event_key with different payload_digest was not rejected")
	}
	// Different eventKey with SAME providerTxn -> ignored_duplicate!
	cb1SameTxn := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord1-same-txn", "accountRef": "merchant-demo-01",
		"attemptRef": att1, "providerTxn": "DTXN-ORD1-A", "amountMinor": "8000", "currency": "CNY", "status": "paid",
	}, nil), 200)["outcome"].(data)
	if cb1SameTxn["result"] != "ignored_duplicate" || cb1SameTxn["replay"] != true {
		t.Fatalf("same provider_txn not deduplicated: %+v", cb1SameTxn)
	}
	drainAll(t, db, "demo")
	requireSQL(t, db, `SELECT count(*)=1 FROM ds_panel.services`)

	// (d) Second REAL payment (different providerTxn) on already-settled order #1 -> suspense, no 2nd delivery, refundable!
	cb1Second := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord1-second-real", "accountRef": "merchant-demo-01",
		"attemptRef": att1, "providerTxn": "DTXN-ORD1-SECOND", "amountMinor": "8000", "currency": "CNY", "status": "paid",
	}, nil), 200)["outcome"].(data)
	if cb1Second["result"] != "suspense" {
		t.Fatalf("second real payment did not divert to suspense: %+v", cb1Second)
	}
	secondPayID := cb1Second["paymentId"].(string)
	drainAll(t, db, "demo")
	requireSQL(t, db, `SELECT count(*)=1 FROM ds_panel.services`)
	requireSQL(t, db, `SELECT balance_minor=8000 FROM ds_panel.accounts WHERE owner_type='suspense'`)
	// Finance refunds second real payment back via original route!
	rf2 := fin.money("admin/payments/refund", "rf-second-real", data{
		"paymentId": secondPayID, "reason": "duplicate", "note": "核实同单重复扣款原路退回",
	}, 200)["refund"].(data)
	if rf2["state"] != "succeeded" {
		t.Fatalf("expected suspense refund succeeded, got %+v", rf2)
	}
	requireSQL(t, db, `SELECT balance_minor=0 FROM ds_panel.accounts WHERE owner_type='suspense'`)

	// (b) Amount mismatch (7500 vs 8000 CNY) AND Currency mismatch (USD vs CNY) -> NEVER settle order or deliver!
	ord2 := newOrderForProduct(buyer, productID, "p2")
	pay2 := buyer.money("orders/checkout", "chk-2", data{"orderId": ord2["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	cbAmtMis := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord2-amt-mis", "accountRef": "merchant-demo-01",
		"attemptRef": pay2["attemptRef"], "providerTxn": "DTXN-ORD2-MIS", "amountMinor": "7500", "currency": "CNY", "status": "paid",
	}, nil), 200)["outcome"].(data)
	if cbAmtMis["result"] != "mismatch" {
		t.Fatalf("expected amount mismatch result, got %+v", cbAmtMis)
	}
	requireSQL(t, db, `SELECT pay_state='unpaid' AND settled_payment_id IS NULL FROM ds_panel.orders WHERE id='`+ord2["id"].(string)+`'`)
	requireSQL(t, db, `SELECT balance_minor=7500 FROM ds_panel.accounts WHERE owner_type='suspense'`)
	fin.money("admin/payments/refund", "rf-amt-mis", data{"paymentId": cbAmtMis["paymentId"], "reason": "amount_mismatch"}, 200)
	requireSQL(t, db, `SELECT balance_minor=0 FROM ds_panel.accounts WHERE owner_type='suspense'`)

	ord3 := newOrderForProduct(buyer, productID, "p3")
	pay3 := buyer.money("orders/checkout", "chk-3", data{"orderId": ord3["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	cbCurMis := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord3-cur-mis", "accountRef": "merchant-demo-01",
		"attemptRef": pay3["attemptRef"], "providerTxn": "DTXN-ORD3-USD", "amountMinor": "8000", "currency": "USD", "status": "paid",
	}, nil), 200)["outcome"].(data)
	if cbCurMis["result"] != "mismatch" {
		t.Fatalf("expected currency mismatch result, got %+v", cbCurMis)
	}
	requireSQL(t, db, `SELECT pay_state='unpaid' AND settled_payment_id IS NULL FROM ds_panel.orders WHERE id='`+ord3["id"].(string)+`'`)
	fin.money("admin/payments/refund", "rf-cur-mis", data{"paymentId": cbCurMis["paymentId"], "reason": "amount_mismatch"}, 200)

	// (c) Late payment on cancelled order AND expired order -> NEVER revive order or deliver; divert to suspense & refund!
	ord4 := newOrderForProduct(buyer, productID, "p4")
	pay4 := buyer.money("orders/checkout", "chk-4", data{"orderId": ord4["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	buyer.do("orders/cancel", data{"id": ord4["id"], "version": 1}, 200)
	cbLateCancel := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord4-late-cancel", "accountRef": "merchant-demo-01",
		"attemptRef": pay4["attemptRef"], "providerTxn": "DTXN-ORD4-LATE", "amountMinor": "8000", "currency": "CNY", "status": "paid",
	}, nil), 200)["outcome"].(data)
	if cbLateCancel["result"] != "suspense" {
		t.Fatalf("late cancelled payment did not enter suspense: %+v", cbLateCancel)
	}
	requireSQL(t, db, `SELECT pay_state='cancelled' AND settled_payment_id IS NULL FROM ds_panel.orders WHERE id='`+ord4["id"].(string)+`'`)
	fin.money("admin/payments/refund", "rf-late-cancel", data{"paymentId": cbLateCancel["paymentId"], "reason": "late_payment"}, 200)

	ord5 := newOrderForProduct(buyer, productID, "p5")
	pay5 := buyer.money("orders/checkout", "chk-5", data{"orderId": ord5["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	execTest(t, db, "UPDATE ds_panel.orders SET expires_at=clock_timestamp()-interval '1 minute' WHERE id=$1", ord5["id"])
	cbLateExp := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-ord5-late-exp", "accountRef": "merchant-demo-01",
		"attemptRef": pay5["attemptRef"], "providerTxn": "DTXN-ORD5-LATE", "amountMinor": "8000", "currency": "CNY", "status": "paid",
	}, nil), 200)["outcome"].(data)
	if cbLateExp["result"] != "suspense" {
		t.Fatalf("late expired payment did not enter suspense: %+v", cbLateExp)
	}
	requireSQL(t, db, `SELECT pay_state='expired' AND settled_payment_id IS NULL FROM ds_panel.orders WHERE id='`+ord5["id"].(string)+`'`)
	fin.money("admin/payments/refund", "rf-late-exp", data{"paymentId": cbLateExp["paymentId"], "reason": "late_payment"}, 200)

	// (e) Active Query (QueryPayment): remote marks paid without sending callback -> finance queries -> order settled!
	ord6 := newOrderForProduct(buyer, productID, "p6")
	pay6 := buyer.money("orders/checkout", "chk-6", data{"orderId": ord6["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	buyer.do("payments/demo/simulate", data{"attemptRef": pay6["attemptRef"], "scenario": "delayed_paid"}, 200)
	requireSQL(t, db, `SELECT pay_state='unpaid' FROM ds_panel.orders WHERE id='`+ord6["id"].(string)+`'`)
	qRes := fin.do("admin/payments/query", data{"paymentId": pay6["id"]}, 200)["query"].(data)
	if qRes["result"] != "settled" {
		t.Fatalf("active QueryPayment did not settle delayed payment: %+v", qRes)
	}
	requireSQL(t, db, `SELECT pay_state='paid' AND settled_payment_id IS NOT NULL FROM ds_panel.orders WHERE id='`+ord6["id"].(string)+`'`)
	drainAll(t, db, "demo")
	// Only ord1 and ord6 ever triggered services!
	requireSQL(t, db, `SELECT count(*)=2 FROM ds_panel.services`)

	// Full ledger reconciliation MUST have zero differences!
	diffs := fin.do(reconcilePath, data{}, 200)["report"].(data)["differences"].([]any)
	if len(diffs) != 0 {
		t.Fatalf("ledger reconciliation found differences: %+v", diffs)
	}
}

func TestPaymentConcurrentCallbacksTopUpManualHoldAndOutOfOrderRefunds(t *testing.T) {
	owner, db := configuredSite(t, "demo", false)
	buyer := owner.member("buyer-conc")
	finUser := owner.member("fin-conc")
	owner.do("admin/users/roles", data{"id": finUser.id, "roles": []string{"finance"}}, 200)
	fin := finUser.another()
	fin.login()
	fin.fresh()
	owner.fresh()

	secret := randomTestSecret(t)
	ch := owner.do("admin/payments/channels", data{
		"pluginId": "demo-checkout", "accountRef": "merchant-conc-01", "name": "并发演示收银",
		"status": "enabled", "signingSecret": secret, "config": data{"refundMode": "pending"},
	}, 200)["channel"].(data)
	chID := ch["id"].(string)

	// 1. Concurrent callbacks: 5 identical + 4 distinct provider_txns simultaneously on one unpaid order.
	productID, ord := setupProductAndOrder(owner, buyer, "conc", "5000")
	pay := buyer.money("orders/checkout", "chk-conc", data{"orderId": ord["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	attRef := pay["attemptRef"].(string)
	now := time.Now().UTC()

	var wg sync.WaitGroup
	start := make(chan struct{})
	sameRaw, _ := json.Marshal(map[string]any{
		"eventKind": "payment", "eventKey": "conc-same-ev", "accountRef": "merchant-conc-01",
		"attemptRef": attRef, "providerTxn": "DTXN-CONC-MAIN", "amountMinor": "5000", "currency": "CNY", "status": "paid",
	})
	tsSame, sigSame := payments.SignDemoCallback([]byte(secret), now, sameRaw)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := sendRawMachineCallback(t, owner.h, chID, sameRaw, tsSame, sigSame)
			if w.Code != 200 {
				t.Errorf("concurrent identical callback returned %d: %s", w.Code, w.Body.String())
			}
		}()
	}
	for i := range 3 {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
				"eventKind": "payment", "eventKey": "conc-extra-" + strconv.Itoa(idx), "accountRef": "merchant-conc-01",
				"attemptRef": attRef, "providerTxn": "DTXN-CONC-EXTRA-" + strconv.Itoa(idx), "amountMinor": "5000", "currency": "CNY", "status": "paid",
			}, nil)
			if w.Code != 200 {
				t.Errorf("concurrent extra callback returned %d: %s", w.Code, w.Body.String())
			}
		}()
	}
	close(start)
	wg.Wait()

	// Exactly 1 payment settled the order; the other 3 distinct provider_txns diverted to suspense (15000 total)!
	requireSQL(t, db, `SELECT count(*)=1 FROM ds_panel.payments WHERE order_id='`+ord["id"].(string)+`' AND state='succeeded'`)
	requireSQL(t, db, `SELECT count(*)=3 FROM ds_panel.payments WHERE order_id='`+ord["id"].(string)+`' AND state='suspense'`)
	requireSQL(t, db, `SELECT balance_minor=15000 FROM ds_panel.accounts WHERE owner_type='suspense'`)
	drainAll(t, db, "demo")
	requireSQL(t, db, `SELECT count(*)=1 FROM ds_panel.services`)

	// 2. External channel top-up (cannot pay topup with balance!) + insufficient balance refund escalates to `manual`!
	topOrd := buyer.money("me/wallet/topup-order", "top-ord-1", data{"amountMinor": "10000"}, 200)["order"].(data)
	// Balance MUST NOT pay a topup order!
	buyer.money("orders/balance", "bal-self-topup", data{"id": topOrd["id"], "version": 1}, 409)
	topPay := buyer.money("orders/checkout", "top-chk-1", data{"orderId": topOrd["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	// Refunding an unconfirmed pending payment MUST fail with 409 refund_not_allowed!
	if fin.money("admin/payments/refund", "rf-unconfirmed", data{"paymentId": topPay["id"], "reason": "customer_request"}, 409)["error"] != "refund_not_allowed" {
		t.Fatal("refund allowed on unconfirmed pending payment")
	}
	result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-topup-paid", "accountRef": "merchant-conc-01",
		"attemptRef": topPay["attemptRef"], "providerTxn": "DTXN-TOPUP-1", "amountMinor": "10000", "currency": "CNY", "status": "paid",
	}, nil), 200)
	if buyer.wallet()["availableMinor"] != "10000" {
		t.Fatalf("wallet not credited after external topup: %+v", buyer.wallet())
	}

	// Buyer spends 5000 from wallet -> only 5000 left -> refunding 10000 top-up MUST escalate to `manual`!
	spendOrd := newOrderForProduct(buyer, productID, "spend")
	buyer.money("orders/balance", "spend-bal", data{"id": spendOrd["id"], "version": 1}, 200)
	manualRf := fin.money("admin/payments/refund", "rf-topup-manual", data{"paymentId": topPay["id"], "reason": "customer_request"}, 200)["refund"].(data)
	if manualRf["state"] != "manual" || manualRf["lastError"] != "insufficient_balance_manual_review" {
		t.Fatalf("expected manual review refund on insufficient balance, got %+v", manualRf)
	}
	// Resolve manual refund by cancelling -> restores order to paid!
	cancelledRf := fin.do("admin/payments/refunds/resolve", data{
		"refundId": manualRf["id"], "action": "cancel", "note": "余额已消费无法全额退回",
	}, 200)["refund"].(data)
	if cancelledRf["state"] != "failed" {
		t.Fatalf("expected manual cancel -> failed, got %+v", cancelledRf)
	}
	requireSQL(t, db, `SELECT pay_state='paid' FROM ds_panel.orders WHERE id='`+topOrd["id"].(string)+`'`)

	// 3. Async pending refund, concurrent refund lock, QueryRefund completion, AND out-of-order stale callbacks!
	ordRf := newOrderForProduct(buyer, productID, "for-rf")
	payRf := buyer.money("orders/checkout", "chk-for-rf", data{"orderId": ordRf["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-for-rf-paid", "accountRef": "merchant-conc-01",
		"attemptRef": payRf["attemptRef"], "providerTxn": "DTXN-FOR-RF", "amountMinor": "5000", "currency": "CNY", "status": "paid",
	}, nil), 200)

	// Launch 5 concurrent refund requests with distinct keys -> ONLY 1 succeeds into `pending`!
	rfStart := make(chan struct{})
	rfCodes := make(chan int, 5)
	var activeRefund data
	var rfMu sync.Mutex
	for i := range 5 {
		k := "rf-conc-" + strconv.Itoa(i)
		go func() {
			<-rfStart
			w := fin.postMoney("admin/payments/refund", k, data{"paymentId": payRf["id"], "reason": "undelivered"})
			if w.Code == 200 {
				rfMu.Lock()
				activeRefund = result(t, w, 200)["refund"].(data)
				rfMu.Unlock()
			}
			rfCodes <- w.Code
		}()
	}
	close(rfStart)
	okCount := 0
	for range 5 {
		if <-rfCodes == 200 {
			okCount++
		}
	}
	if okCount != 1 || activeRefund == nil || activeRefund["state"] != "pending" {
		t.Fatalf("expected exactly 1 pending refund under concurrency, okCount=%d refund=%+v", okCount, activeRefund)
	}
	requireSQL(t, db, `SELECT pay_state='refund_pending' FROM ds_panel.orders WHERE id='`+ordRf["id"].(string)+`'`)

	// Complete the pending refund at the remote demo provider, then resolve via active QueryRefund!
	refundNo := activeRefund["refundNo"].(string)
	execTest(t, db, "UPDATE ds_panel.demo_payment_refunds SET status='succeeded',updated_at=clock_timestamp() WHERE refund_no=$1", refundNo)
	queriedRf := fin.do("admin/payments/refunds/query", data{"refundId": activeRefund["id"]}, 200)["refund"].(data)
	if queriedRf["state"] != "succeeded" {
		t.Fatalf("QueryRefund did not finalize succeeded refund: %+v", queriedRf)
	}
	requireSQL(t, db, `SELECT pay_state='refunded' FROM ds_panel.orders WHERE id='`+ordRf["id"].(string)+`'`)

	// Out-of-order stale callbacks AFTER succeeded: pending, failed, duplicate succeeded -> ALL ignored, ZERO 2nd reversal!
	for _, staleStatus := range []string{"pending", "failed", "succeeded"} {
		staleOut := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
			"eventKind": "refund", "eventKey": "stale-rf-" + staleStatus, "accountRef": "merchant-conc-01",
			"refundNo": refundNo, "remoteRef": queriedRf["remoteRef"], "providerTxn": "DTXN-FOR-RF",
			"amountMinor": "5000", "currency": "CNY", "status": staleStatus,
		}, nil), 200)["outcome"].(data)
		if staleOut["result"] != "refund_ignored_stale" {
			t.Fatalf("out-of-order refund status %q not ignored: %+v", staleStatus, staleOut)
		}
	}
	requireSQL(t, db, `SELECT count(*)=1 FROM ds_panel.refunds WHERE payment_id='`+payRf["id"].(string)+`' AND state='succeeded'`)
	requireSQL(t, db, `SELECT pay_state='refunded' FROM ds_panel.orders WHERE id='`+ordRf["id"].(string)+`'`)

	// Over-refund attempt after succeeded MUST be rejected!
	if fin.money("admin/payments/refund", "rf-over-after-done", data{"paymentId": payRf["id"], "reason": "duplicate"}, 409)["error"] != "refund_exceeds_refundable" {
		t.Fatal("over-refund allowed after succeeded refund")
	}

	// 4. Test refund failure restores held user balance & order pay_state='paid'.
	topOrd2 := buyer.money("me/wallet/topup-order", "top-ord-2", data{"amountMinor": "2000"}, 200)["order"].(data)
	topPay2 := buyer.money("orders/checkout", "top-chk-2", data{"orderId": topOrd2["id"], "version": 1, "channelId": chID}, 200)["payment"].(data)
	result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "payment", "eventKey": "ev-topup2-paid", "accountRef": "merchant-conc-01",
		"attemptRef": topPay2["attemptRef"], "providerTxn": "DTXN-TOPUP-2", "amountMinor": "2000", "currency": "CNY", "status": "paid",
	}, nil), 200)
	// Available is now 5000 + 2000 = 7000; initiating 2000 pending topup refund locks 2000 held!
	pendTopRf := fin.money("admin/payments/refund", "rf-topup2-pend", data{"paymentId": topPay2["id"], "reason": "customer_request"}, 200)["refund"].(data)
	if pendTopRf["state"] != "pending" || pendTopRf["heldMinor"] != "2000" {
		t.Fatalf("expected pending topup refund with 2000 held, got %+v", pendTopRf)
	}
	if buyer.wallet()["heldMinor"] != "2000" || buyer.wallet()["availableMinor"] != "5000" {
		t.Fatalf("expected 2000 held / 5000 available, got %+v", buyer.wallet())
	}
	// Remote refund fails -> releases 2000 held balance & restores order to paid!
	failOut := result(t, sendMachineCallback(t, owner.h, chID, []byte(secret), now, map[string]any{
		"eventKind": "refund", "eventKey": "ev-topup2-rf-fail", "accountRef": "merchant-conc-01",
		"refundNo": pendTopRf["refundNo"], "remoteRef": pendTopRf["remoteRef"], "providerTxn": "DTXN-TOPUP-2",
		"amountMinor": "2000", "currency": "CNY", "status": "failed", "failureCode": "provider_declined",
	}, nil), 200)["outcome"].(data)
	if failOut["result"] != "refund_failed" {
		t.Fatalf("expected refund_failed, got %+v", failOut)
	}
	if buyer.wallet()["heldMinor"] != "0" || buyer.wallet()["availableMinor"] != "7000" {
		t.Fatalf("held balance not released after failed refund: %+v", buyer.wallet())
	}
	requireSQL(t, db, `SELECT pay_state='paid' FROM ds_panel.orders WHERE id='`+topOrd2["id"].(string)+`'`)

	// Full ledger reconciliation MUST have zero differences!
	diffs := fin.do(reconcilePath, data{}, 200)["report"].(data)["differences"].([]any)
	if len(diffs) != 0 {
		t.Fatalf("ledger reconciliation found differences: %+v", diffs)
	}
}
