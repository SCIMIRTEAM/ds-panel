package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"ds-panel/internal/platform"
)

func (b *browser) postMoney(path, key string, body data) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	r := local("POST", "/api/v1/"+path, string(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", b.csrf)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	r.AddCookie(b.cookie)
	return call(b.h, r)
}
func (b *browser) money(path, key string, body data, status int) data {
	b.t.Helper()
	return result(b.t, b.postMoney(path, key, body), status)
}
func (b *browser) wallet() data { return b.do("me/wallet", nil, 200)["wallet"].(data) }

const creditPath = "me/wallet/topup"
const payPath = "orders/balance"
const refundPath = "admin/orders/refund"
const reconcilePath = "admin/ledger/reconcile"

func topup(amount string) data { return data{"amountMinor": amount} }

func TestDemoGate(t *testing.T) {
	for _, mode := range []string{"demo", "production"} {
		t.Run(mode, func(t *testing.T) {
			b, _ := configuredSite(t, mode, mode == "production")
			if b.do("auth/session", nil, 200)["demoTopUp"] != false {
				t.Fatal("demo exposed")
			}
			if b.money(creditPath, "credit", topup("10000"), 403)["error"] != "demo_disabled" || b.wallet()["balanceMinor"] != "0" {
				t.Fatal("demo gate bypass")
			}
		})
	}
}
func buyerOrders(owner, b *browser) []data {
	id := owner.do("admin/products", data{"name": "通用计算", "sku": "COMPUTE", "optionsSchema": data{}}, 200)["id"]
	account := owner.do("admin/upstreams", data{"name": "模拟资源", "status": "enabled"}, 200)["id"]
	owner.do("admin/mappings", data{"productId": id, "accountId": account, "remoteSku": "STANDARD", "optionMap": data{}}, 200)
	owner.do("admin/prices", data{"productId": id, "cycle": "month", "amountMinor": "8000", "renewMinor": "8000", "currency": "CNY"}, 200)
	owner.do("admin/products/status", data{"id": id, "version": 1, "status": "published"}, 200)
	var orders []data
	for _, key := range []string{"first", "second"} {
		quote := b.do("quotes", data{"productId": id, "cycle": "month", "options": data{}}, 200)["quote"].(data)
		o := result(b.t, b.purchase(key, data{"quoteId": quote["id"]}), 200)["order"].(data)
		orders = append(orders, data{"id": o["id"], "version": 1})
	}
	return orders
}
func execTest(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal("fixture mutation failed")
	}
}
func requireSQL(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	var ok bool
	if err := db.QueryRow(q).Scan(&ok); err != nil || !ok {
		t.Fatal("database invariant failed")
	}
}
func TestLedgerSettlement(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer, other := owner.member("buyer"), owner.member("other")
	if buyer.wallet()["availableMinor"] != "0" {
		t.Fatal("initial wallet")
	}
	bad := *buyer
	bad.csrf = ""
	bad.money(creditPath, "credit", topup("10000"), 403)
	buyer.money(creditPath, "", topup("10000"), 400)
	buyer.money(creditPath, "credit", data{"amountMinor": 10000}, 400)
	buyer.money(creditPath, "credit", topup("-1"), 422)
	credit := buyer.money(creditPath, "credit", topup("10000"), 200)["settlement"].(data)
	if buyer.money(creditPath, "credit", topup("10000"), 200)["settlement"].(data)["replay"] != true {
		t.Fatal("credit replay")
	}
	buyer.money(creditPath, "credit", topup("10001"), 409)
	buyer.money(payPath, "self", data{"id": credit["orderId"], "version": 2}, 409)
	if buyer.wallet()["balanceMinor"] != "10000" {
		t.Fatal("wrong initial credit")
	}
	orders := buyerOrders(owner, buyer)
	other.money(payPath, "steal", orders[0], 404)
	other.do("me/wallet?id="+buyer.id, nil, 400)
	bad.money(payPath, "bad", orders[0], 403)
	buyer.money(payPath, "bad", data{"id": orders[0]["id"], "version": 1, "amountMinor": "1"}, 400)
	buyer.money(payPath, "stale", data{"id": orders[0]["id"], "version": 2}, 409)
	execTest(t, db, "UPDATE ds_panel.accounts SET held_minor=2500 WHERE owner_id=$1", buyer.id)
	if buyer.wallet()["availableMinor"] != "7500" {
		t.Fatal("held amount counted as available")
	}
	buyer.money(payPath, "held", orders[0], 409)
	execTest(t, db, "UPDATE ds_panel.accounts SET held_minor=0 WHERE owner_id=$1", buyer.id)
	secondSession := buyer.another()
	secondSession.login()
	type answer struct {
		i int
		w *httptest.ResponseRecorder
	}
	replies := make(chan answer, 2)
	start := make(chan struct{})
	keys := []string{"pay-a", "pay-b"}
	for i, b := range []*browser{buyer, secondSession} {
		go func() { <-start; replies <- answer{i, b.postMoney(payPath, keys[i], orders[i])} }()
	}
	close(start)
	paid := -1
	for range 2 {
		a := <-replies
		if a.w.Code == 200 {
			if paid != -1 {
				t.Fatal("double spend")
			}
			paid = a.i
		} else if result(t, a.w, 409)["error"] != "insufficient_balance" {
			t.Fatal("missing insufficient funds")
		}
	}
	if paid == -1 || buyer.wallet()["availableMinor"] != "2000" {
		t.Fatal("expected one successful purchase")
	}
	buyer.money(payPath, keys[paid], orders[paid], 200)
	buyer.money(payPath, keys[paid], orders[1-paid], 409)
	buyer.money(payPath, "different", orders[paid], 409)
	if len(other.wallet()["entries"].([]any)) != 0 {
		t.Fatal("wallet leak")
	}
	requireSQL(t, db, `SELECT count(*)=2 AND bool_and(n=2 AND net=0) FROM (SELECT txn_id,count(*) n,sum(delta_minor) net FROM ds_panel.ledger_entries GROUP BY txn_id) t`)
	requireSQL(t, db, `SELECT (SELECT count(*) FROM ds_panel.payments)=2 AND (SELECT count(*) FROM ds_panel.outbox_events)=2 AND (SELECT count(*) FROM ds_panel.jobs)=4`)
	refund := data{"id": orders[paid]["id"], "version": 2, "reason": "undelivered"}
	buyer.money(refundPath, "refund", refund, 403)
	owner.money(refundPath, "reverse-credit", data{"id": credit["orderId"], "version": 2, "reason": "customer_request"}, 409)
	for _, role := range []string{"support", "operations", "finance"} {
		owner.do("admin/users/roles", data{"id": other.id, "roles": []string{role}}, 200)
		staff := other.another()
		staff.login()
		if role != "finance" {
			staff.fresh()
			staff.money(refundPath, "refund", refund, 403)
			staff.do(reconcilePath, data{}, 403)
			staff.do("admin/jobs", nil, 403)
			continue
		}
		if staff.money(refundPath, "refund", refund, 403)["error"] != "reauth_required" {
			t.Fatal("reauth")
		}
		staff.fresh()
		staff.money(refundPath, "refund", refund, 200)
		staff.money(refundPath, "refund", refund, 200)
		staff.money(refundPath, "repeat", refund, 409)
		staff.do("admin/jobs", nil, 200)
	}
	if buyer.wallet()["balanceMinor"] != "10000" {
		t.Fatal("refund failed")
	}
	requireSQL(t, db, `SELECT count(*)=1 FROM ds_panel.refunds r JOIN ds_panel.payments p ON p.id=r.payment_id JOIN ds_panel.ledger_transactions t ON t.id=r.txn_id AND t.reversal_of=p.txn_id`)
	report := func() []any { return owner.do(reconcilePath, data{}, 200)["report"].(data)["differences"].([]any) }
	if len(report()) != 0 {
		t.Fatal("false discrepancy")
	}
	execTest(t, db, "UPDATE ds_panel.accounts SET balance_minor=balance_minor+1 WHERE owner_id=$1", buyer.id)
	if d := report(); len(d) != 1 || d[0].(data)["category"] != "account" {
		t.Fatal("corrupt snapshot undetected")
	}
	if buyer.money(creditPath, "blocked", topup("100"), 409)["error"] != "ledger_frozen" {
		t.Fatal("failed to freeze")
	}
	if owner.do("admin/ledger", nil, 200)["overview"].(data)["frozen"] != true {
		t.Fatal("admin report")
	}
	execTest(t, db, "UPDATE ds_panel.accounts SET balance_minor=balance_minor-1 WHERE owner_id=$1", buyer.id)
	if len(report()) != 0 {
		t.Fatal("recheck")
	}
	execTest(t, db, "UPDATE ds_panel.orders SET pay_state='paid' WHERE id=$1", refund["id"])
	if len(report()) == 0 {
		t.Fatal("refund mismatch undetected")
	}
	execTest(t, db, "UPDATE ds_panel.orders SET pay_state='refunded' WHERE id=$1", refund["id"])
	if len(report()) != 0 {
		t.Fatal("recheck")
	}
	owner.money(refundPath, "reverse-credit", data{"id": credit["orderId"], "version": 2, "reason": "customer_request"}, 200)
	if buyer.wallet()["balanceMinor"] != "0" || len(report()) != 0 {
		t.Fatal("credit refund")
	}
	requireSQL(t, db, `SELECT count(*)=4 FROM ds_panel.ledger_transactions t JOIN ds_panel.audit_logs a USING(request_id) WHERE a.outcome='success'`)
}

func TestLedgerConstraints(t *testing.T) {
	b, db := configuredSite(t, "demo", true)
	b.money(creditPath, "credit", topup("100"), 200)
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	for _, q := range []string{"UPDATE ledger_entries SET delta_minor=0", "DELETE FROM ledger_entries", "UPDATE ledger_transactions SET kind='purchase'", "DELETE FROM ledger_transactions", "UPDATE accounts SET held_minor=101 WHERE owner_type='user'", "INSERT INTO ledger_entries SELECT t.id,a.id,t.currency,1 FROM ledger_transactions t CROSS JOIN accounts a WHERE a.owner_type='sales'"} {
		if _, err := db.Exec(q); err == nil {
			t.Fatal("unsafe write accepted")
		}
	}
	for i, q := range []string{"", "WHERE owner_type='user'", "WHERE owner_type<>'sales'"} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal("transaction")
		}
		if _, err = tx.Exec("INSERT INTO ledger_transactions(business_key,kind,currency) VALUES('invalid','topup','CNY')"); err != nil {
			t.Fatal("posting fixture")
		}
		if i != 0 {
			if _, err = tx.Exec("INSERT INTO ledger_entries SELECT t.id,a.id,t.currency,1 FROM ledger_transactions t CROSS JOIN accounts a " + q + " AND t.business_key='invalid'"); err != nil {
				t.Fatal("line fixture")
			}
		}
		if tx.Commit() == nil {
			t.Fatal("unbalanced commit")
		}
	}
	if b.wallet()["balanceMinor"] != "100" {
		t.Fatal("rollback snapshot")
	}
}

func TestOutboxRestart(t *testing.T) {
	b, db := configuredSite(t, "demo", true)
	b.money(creditPath, "credit", topup("100"), 200)
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	ctx := t.Context()
	w := platform.Worker{DB: db}
	old, err := w.Claim(ctx)
	if err != nil || w.Renew(ctx, old) != nil {
		t.Fatal("claim or renewal")
	}
	if w.Drain(ctx) != nil {
		t.Fatal("independent subscriber")
	}
	requireSQL(t, db, "SELECT count(*)=1 FROM event_deliveries WHERE state='done'")
	execTest(t, db, "UPDATE jobs SET lease_until=now() WHERE status='running'")
	next := platform.Worker{DB: db}
	renewed, err := next.Claim(ctx)
	if err != nil || renewed.ID != old.ID || renewed.Token <= old.Token {
		t.Fatal("takeover")
	}
	if !errors.Is(w.Renew(ctx, old), platform.ErrLease) || !errors.Is(w.Finish(ctx, old, false), platform.ErrLease) {
		t.Fatal("stale worker")
	}
	if next.Finish(ctx, renewed, false) != nil {
		t.Fatal("ack")
	}
	execTest(t, db, "UPDATE jobs SET status='queued',run_at=now()")
	if next.Drain(ctx) != nil {
		t.Fatal("repeat delivery")
	}
	requireSQL(t, db, "SELECT (SELECT count(*) FROM order_timeline)=1 AND (SELECT count(*) FROM settlement_receipts)=1 AND (SELECT count(*) FROM ledger_transactions)=1")
	if b.wallet()["balanceMinor"] != "100" {
		t.Fatal("duplicate credit")
	}
	// Simulate a persistently inconsistent notification. The timeline can
	// still complete while the independent settlement subscriber backs off.
	b.money(creditPath, "another", topup("100"), 200)
	execTest(t, db, "UPDATE outbox_events SET payload='{}' WHERE event_id NOT IN (SELECT event_id FROM order_timeline)")
	for range 5 {
		if err := next.Drain(ctx); err != nil {
			t.Fatal("retry")
		}
		execTest(t, db, "UPDATE jobs SET run_at=now() WHERE status='queued'")
	}
	requireSQL(t, db, `SELECT (SELECT count(*) FROM jobs WHERE status='review' AND subscriber='settlement' AND attempts=5)=1
 AND (SELECT count(*) FROM jobs WHERE status='done' AND subscriber='timeline')=2
 AND EXISTS(SELECT FROM audit_logs WHERE action='outbox.review')`)
}

func TestCreditAtomicity(t *testing.T) {
	b, db := configuredSite(t, "demo", true)
	// Force the last write of the business transaction to fail.
	execTest(t, db, "ALTER TABLE ds_panel.jobs ADD CONSTRAINT simulated_outage CHECK (false)")
	b.money(creditPath, "same", topup("9007199254740993"), 503)
	requireSQL(t, db, `SELECT NOT EXISTS(SELECT FROM ds_panel.orders) AND NOT EXISTS(SELECT FROM ds_panel.payments)
 AND NOT EXISTS(SELECT FROM ds_panel.ledger_transactions) AND NOT EXISTS(SELECT FROM ds_panel.outbox_events)
 AND NOT EXISTS(SELECT FROM ds_panel.idempotency_keys) AND NOT EXISTS(SELECT FROM ds_panel.accounts WHERE balance_minor<>0)`)
	execTest(t, db, "ALTER TABLE ds_panel.jobs DROP CONSTRAINT simulated_outage")
	replies := make(chan *httptest.ResponseRecorder, 6)
	for range 6 {
		go func() { replies <- b.postMoney(creditPath, "same", topup("9007199254740993")) }()
	}
	fresh := 0
	for range 6 {
		if result(t, <-replies, 200)["settlement"].(data)["replay"] == false {
			fresh++
		}
	}
	if fresh != 1 || b.wallet()["balanceMinor"] != "9007199254740993" {
		t.Fatal("duplicate credit or loss of precision")
	}
	b.money(creditPath, "overflow", topup("9223372036854775807"), 409)
	requireSQL(t, db, "SELECT count(*)=1 FROM ds_panel.payments")

	// Hold one candidate in another connection. The worker must claim the other
	// job without waiting for this transaction to be released.
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	db.SetMaxOpenConns(2)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal("lock fixture")
	}
	defer tx.Rollback()
	var locked string
	if tx.QueryRow("SELECT id FROM ds_panel.jobs ORDER BY run_at,id LIMIT 1 FOR UPDATE").Scan(&locked) != nil {
		t.Fatal("job fixture")
	}
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	l, err := (platform.Worker{DB: db}).Claim(ctx)
	if err != nil || l.ID == locked {
		t.Fatal("did not skip locked job")
	}
}
