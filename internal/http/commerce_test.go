package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (b *browser) purchase(key string, body data) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	r := local("POST", "/api/v1/orders", string(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", b.csrf)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	r.AddCookie(b.cookie)
	return call(b.h, r)
}
func result(t *testing.T, w *httptest.ResponseRecorder, status int) data {
	t.Helper()
	var obj data
	if json.Unmarshal(w.Body.Bytes(), &obj) != nil || w.Code != status {
		t.Fatalf("purchase got %d, expected %d", w.Code, status)
	}
	return obj
}
func items(b *browser) []any {
	return b.do("products", nil, 200)["catalog"].(data)["products"].([]any)
}
func TestCommerce(t *testing.T) {
	owner, db := installedMode(t, "production")
	a, b := owner.member("buyer-a"), owner.member("buyer-b")
	product := data{"name": "通用计算", "sku": "BASIC-1", "optionsSchema": data{"区域": []string{"一区", "二区"}}, "purchaseLimit": 1}
	a.do("admin/products", nil, 403)
	a.do("admin/products", product, 403)
	noCSRF := *owner
	noCSRF.csrf = ""
	noCSRF.do("admin/products", product, 403)
	id := owner.do("admin/products", product, 200)["id"].(string)
	if len(items(a)) != 0 {
		t.Fatal("draft visible")
	}
	account := owner.do("admin/upstreams", data{"name": "通用账号", "status": "enabled"}, 200)["id"]
	mapping := data{"productId": id, "accountId": account, "remoteSku": "GENERIC", "optionMap": data{"区域": "region"}}
	price := data{"productId": id, "cycle": "month", "amountMinor": "9007199254740993", "renewMinor": "9223372036854775807", "currency": "CNY"}
	state := data{"id": id, "status": "published", "version": 1}
	owner.do("admin/products/status", state, 409)
	price["currency"] = "USD"
	owner.do("admin/prices", price, 422)
	price["currency"] = "CNY"
	owner.do("admin/prices", price, 200)
	owner.do("admin/products/status", state, 409)
	owner.do("admin/mappings", mapping, 200)
	owner.do("admin/products/status", state, 200)
	owner.do("admin/products/status", state, 409)
	if len(items(a)) != 1 {
		t.Fatal("published product unavailable")
	}
	selection := data{"productId": id, "cycle": "month", "options": data{"区域": "未知"}}
	a.do("quotes", selection, 422)
	selection["options"] = data{"区域": "一区"}
	selection["amountMinor"] = "0"
	a.do("quotes", selection, 400)
	delete(selection, "amountMinor")
	quote := func(b *browser) data {
		t.Helper()
		q := b.do("quotes", selection, 200)["quote"].(data)
		if q["snapshot"].(data)["renewMinor"] != "9223372036854775807" {
			t.Fatal("amount precision lost")
		}
		return data{"quoteId": q["id"]}
	}
	first, second := quote(a), quote(a)
	result(t, a.purchase("", first), 400)
	result(t, a.purchase("try", data{"quoteId": first["quoteId"], "snapshot": data{}}), 400)
	result(t, b.purchase("try", first), 404)
	const n = 10
	done := make(chan *httptest.ResponseRecorder, n)
	for range n {
		go func() { done <- a.purchase("retry", first) }()
	}
	var order data
	for range n {
		row := result(t, <-done, 200)["order"].(data)
		if order != nil && row["id"] != order["id"] {
			t.Fatal("divergent idempotent result")
		}
		order = row
	}
	if result(t, a.purchase("retry", second), 409)["error"] != "idempotency_conflict" {
		t.Fatal("key reused")
	}
	result(t, a.purchase("other", first), 409)
	if result(t, a.purchase("again", second), 409)["error"] != "purchase_limit" {
		t.Fatal("limit bypass")
	}
	oid := order["id"].(string)
	change := data{"id": oid, "version": 1}
	b.do("orders?id="+oid, nil, 404)
	b.do("orders/cancel", change, 404)
	b.do("orders/pay", change, 404)
	a.do("admin/orders/cancel", change, 403)
	if a.do("orders/pay", change, 409)["error"] != "payment_unconfigured" {
		t.Fatal("must block production checkout")
	}
	var ok bool
	if db.QueryRow(`SELECT (SELECT count(*) FROM ds_panel.orders)=1 AND (SELECT count(*) FROM ds_panel.order_items)=1
 AND (SELECT count(*) FROM ds_panel.idempotency_keys)=1 AND (SELECT pay_state='unpaid' FROM ds_panel.orders)`).Scan(&ok) != nil || !ok {
		t.Fatal("wrong transaction result")
	}
	price["amountMinor"] = "1111"
	price["validFrom"] = time.Now().Add(time.Hour)
	owner.do("admin/prices", price, 200)
	if items(a)[0].(data)["prices"].([]any)[0].(data)["amountMinor"] != "9007199254740993" {
		t.Fatal("future price used")
	}
	delete(price, "validFrom")
	owner.do("admin/prices", price, 200)
	if result(t, a.purchase("reprice", second), 409)["error"] != "quote_changed" {
		t.Fatal("old revision accepted")
	}
	third := quote(a)
	mapping["remoteSku"] = "GENERIC-NEXT"
	owner.do("admin/mappings", mapping, 200)
	if result(t, a.purchase("remap", third), 409)["error"] != "quote_changed" {
		t.Fatal("old mapping accepted")
	}
	fourth := quote(a)
	if _, err := db.Exec("UPDATE ds_panel.quotes SET expires_at=now() WHERE id=$1", fourth["quoteId"]); err != nil {
		t.Fatal("expiry fixture")
	}
	if result(t, a.purchase("expired", fourth), 409)["error"] != "quote_expired" {
		t.Fatal("expiry ignored")
	}
	tampered := quote(a)
	if _, err := db.Exec("UPDATE ds_panel.quotes SET snapshot=jsonb_set(snapshot,'{amountMinor}','\"1\"') WHERE id=$1", tampered["quoteId"]); err == nil {
		t.Fatal("database accepted inconsistent amount")
	}
	if _, err := db.Exec(`UPDATE ds_panel.quotes SET snapshot=jsonb_set(snapshot,'{sku}','"WRONG"') WHERE id=$1`, tampered["quoteId"]); err != nil {
		t.Fatal("quote fixture")
	}
	result(t, a.purchase("tamper", tampered), 409)
	for _, stmt := range []string{"UPDATE ds_panel.product_prices SET amount_minor=0", "DELETE FROM ds_panel.product_mappings", "UPDATE ds_panel.order_items SET snapshot='{}'"} {
		if _, err := db.Exec(stmt); err == nil {
			t.Fatal("history mutable")
		}
	}
	orders := owner.do("admin/orders?orderNo="+order["orderNo"].(string)+"&user="+a.id+"&status=unpaid", nil, 200)["orders"].([]any)
	if len(orders) != 1 {
		t.Fatal("admin filters")
	}
	a.do("orders/cancel", data{"id": oid, "version": 2}, 409)
	cancel := make(chan int, 2)
	for range 2 {
		go func() { cancel <- a.send("POST", "orders/cancel", change).Code }()
	}
	if status1, status2 := <-cancel, <-cancel; !(status1 == 200 && status2 == 409 || status1 == 409 && status2 == 200) {
		t.Fatal("concurrent cancellation")
	}
	if result(t, a.purchase("retry", first), 200)["order"].(data)["payState"] != "cancelled" {
		t.Fatal("replayed order recreated")
	}
	fresh := result(t, b.purchase("retry", quote(b)), 200)["order"].(data)
	owner.do("admin/orders/cancel", data{"id": fresh["id"], "version": 1}, 200)
	unused := quote(a)
	upstream := data{"name": "通用账号", "id": account, "status": "disabled", "version": 1}
	owner.do("admin/upstreams", upstream, 200)
	a.do("quotes", selection, 409)
	result(t, a.purchase("disabled", unused), 409)
	upstream["version"], upstream["status"] = 2, "enabled"
	owner.do("admin/upstreams", upstream, 200)
	later := result(t, a.purchase("later", quote(a)), 200)["order"].(data)
	if _, err := db.Exec("UPDATE ds_panel.orders SET expires_at=now() WHERE id=$1", later["id"]); err != nil {
		t.Fatal("order expiry fixture")
	}
	expiredOrder := data{"id": later["id"], "version": 1}
	a.do("orders/cancel", expiredOrder, 409)
	a.do("orders/pay", expiredOrder, 409)
	if len(a.do("orders?status=expired", nil, 200)["orders"].([]any)) != 1 {
		t.Fatal("expired filter")
	}
	product["id"], product["version"], product["name"] = id, 2, "通用计算新版"
	owner.do("admin/products", product, 200)
	owner.do("admin/products", product, 409)
	result(t, a.purchase("edited", unused), 409)
	state["version"], state["status"] = 3, "offline"
	owner.do("admin/products/status", state, 200)
	if len(items(a)) != 0 {
		t.Fatal("offline visible")
	}
	state["version"], state["status"] = 4, "archived"
	owner.do("admin/products/status", state, 200)
	owner.do("admin/prices", price, 409)
	a.do("quotes", selection, 409)
	old := a.do("orders?id="+oid, nil, 200)["orders"].([]any)[0].(data)
	if old["name"] != "通用计算" || old["amountMinor"] != "9007199254740993" || old["snapshot"].(data)["amountMinor"] != old["amountMinor"] || old["snapshot"].(data)["mappingRevision"] != 1.0 {
		t.Fatal("snapshot changed")
	}
	owner.do("admin/users/roles", data{"id": b.id, "roles": []string{"support"}}, 200)
	support := b.another()
	support.login()
	raw, _ := json.Marshal(support.do("admin/orders", nil, 200))
	if strings.Contains(string(raw), "snapshot") || strings.Contains(string(raw), a.id) {
		t.Fatal("unredacted summary")
	}
	support.do("admin/orders/cancel", change, 403)
	support.do("admin/upstreams", data{}, 403)
	if db.QueryRow(`SELECT count(DISTINCT action)>=6 FROM ds_panel.audit_logs WHERE action IN ('admin.price.append','admin.mapping.append','admin.product.save','order.create','order.cancel','admin.order.cancel') AND outcome='success'`).Scan(&ok) != nil || !ok {
		t.Fatal("missing audit")
	}
}
