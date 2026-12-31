package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ds-panel/internal/install"
)

func TestCatalogImport(t *testing.T) {
	owner, db := installed(t)
	buyer := owner.member("shopper")
	create := func(name, plugin string) string {
		return owner.do("admin/upstreams", data{"name": name, "pluginId": plugin, "status": "enabled"}, 200)["id"].(string)
	}
	unsupported := create("占位", "placeholder")
	if owner.do("admin/catalog/pull", data{"accountId": unsupported}, 422)["error"] != "catalog_unsupported" {
		t.Fatal("unsupported adapter")
	}
	id := create("演示", "mock")
	request := data{"accountId": id}
	path := "admin/catalog?accountId=" + id
	buyer.do(path, nil, 403)
	buyer.do("admin/catalog/pull", request, 403)
	owner.do("admin/catalog/pull", request, 200)
	read := func() data { return owner.do(path, nil, 200)["directory"].(data) }
	d := read()
	if len(d["items"].([]any)) != 3 || d["revision"] != read()["revision"] {
		t.Fatal("missing cached catalog")
	}
	first := data{"remoteSku": "demo-1", "group": "本地", "prices": data{"month": "1100", "quarter": "3100", "year": "11000"}}
	second := data{"remoteSku": "demo-2", "prices": data{"month": "-1"}}
	batch := data{"accountId": id, "revision": d["revision"], "items": []data{first, second}}
	const route = "admin/catalog/import"
	buyer.do(route, batch, 403)
	execTest(t, db, "UPDATE ds_panel.sessions SET reauthenticated_at=now()-interval '10 minutes' WHERE user_id=$1", owner.id)
	if owner.do(route, batch, 403)["error"] != "reauth_required" {
		t.Fatal("missing reauth")
	}
	owner.fresh()
	owner.do(route, batch, 422)
	requireSQL(t, db, "SELECT NOT EXISTS(SELECT FROM ds_panel.products) AND NOT EXISTS(SELECT FROM ds_panel.product_groups)")
	second["prices"] = data{"month": "3600"}
	if owner.do(route, batch, 200)["result"].(data)["created"] != float64(2) || owner.do(route, batch, 200)["result"].(data)["skipped"] != float64(2) {
		t.Fatal("duplicate import")
	}
	requireSQL(t, db, `SELECT (SELECT count(*) FROM ds_panel.products WHERE status='draft')=2 AND
 (SELECT count(*) FROM ds_panel.product_prices)=4 AND (SELECT count(*) FROM ds_panel.product_mappings)=2 AND
 EXISTS(SELECT FROM ds_panel.audit_logs WHERE action='admin.catalog.import' AND outcome='success' AND metadata->>'created'='2')`)
	if len(items(buyer)) != 0 {
		t.Fatal("draft visible")
	}
	existing := read()["imported"].(data)["demo-1"].(string)
	execTest(t, db, `UPDATE ds_panel.products SET name='本地名称',source_data=source_data||'{"cpu":10,"systems":[]}' WHERE id=$1`, existing)
	first["updateId"] = existing
	first["prices"] = data{"month": "9999"}
	batch["status"] = "published"
	owner.do(route, batch, 200)
	requireSQL(t, db, `SELECT name='本地名称' AND group_name='本地' AND status='draft' AND source_data->>'cpu'='2' AND jsonb_array_length(source_data->'systems')=2 AND
 (SELECT count(*) FROM ds_panel.product_prices)=4 FROM ds_panel.products WHERE source_sku='demo-1'`)
	owner.do("admin/catalog/pull", request, 200)
	owner.do(route, batch, 409)
	other := create("第二个", "mock")
	owner.do("admin/catalog/pull", data{"accountId": other}, 200)
	otherDir := owner.do("admin/catalog?accountId="+other, nil, 200)["directory"].(data)
	owner.do(route, data{"accountId": other, "revision": otherDir["revision"], "items": []data{second}, "status": "published"}, 200)
	public := items(buyer)
	if len(public) != 1 || public[0].(data)["source"] != nil || public[0].(data)["specs"].(data)["cpu"] != float64(4) {
		t.Fatal("account isolation or cost leak")
	}
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	execTest(t, db, "UPDATE upstream_catalogs SET fetched_at=now()-interval '20 minutes' WHERE account_id=$1", id)
	run := &install.Runtime{DB: db, Settings: install.Settings{Mode: "demo"}}
	f := catalogFetcher(run, nil, upstreamRegistry(run))
	if err := f.Due(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.Due(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireSQL(t, db, "SELECT count(*)=1 AND bool_and(scheduled AND success AND checked=2) FROM catalog_sync_log")
}

func TestCatalogRESTSync(t *testing.T) {
	owner, db := installed(t)
	owner.fresh()
	var reply atomic.Value
	write := func(cost string, stock int, available bool) {
		raw, _ := json.Marshal(data{"items": []data{{"remoteSku": "one", "name": "测试", "stock": stock, "available": available, "costs": data{"monthly": cost}}}})
		reply.Store(string(raw))
	}
	write("1000", -1, true)
	started, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if first.CompareAndSwap(false, true) {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if r.Method != "GET" || r.URL.Path != "/catalog" || r.Header.Get("Authorization") != "Bearer local-test" {
			http.Error(w, "unexpected request", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(reply.Load().(string)))
	}))
	defer srv.Close()
	owner.do("admin/upstreams/endpoints", data{"id": "local-catalog", "name": "本地目录", "baseUrl": srv.URL, "status": "enabled", "allowLocal": true}, 200)
	id := owner.do("admin/upstreams", data{"name": "测试账号", "pluginId": "generic-rest", "status": "enabled", "endpointId": "local-catalog", "apiSecret": "local-test", "rest": data{"cycleMap": data{"month": "monthly"}}}, 200)["id"].(string)
	req := data{"accountId": id}
	// Even a second session cannot start a sync while the pull is in flight.
	other := owner.another()
	other.login()
	done := make(chan int, 1)
	go func() { done <- owner.send("POST", "admin/catalog/pull", req).Code }()
	select {
	case <-started:
		blocked := other.send("POST", "admin/catalog/sync", req)
		close(release)
		if blocked.Code != 409 || <-done != 200 {
			t.Fatal("overlapping pull and sync")
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("pull did not reach the fixture")
	}
	read := func() data { return owner.do("admin/catalog?accountId="+id, nil, 200)["directory"].(data) }
	owner.do("admin/catalog/import", data{"accountId": id, "revision": read()["revision"], "items": []data{{"remoteSku": "one", "prices": data{"month": "2000"}}}, "status": "published"}, 200)
	selection := data{"productId": read()["imported"].(data)["one"], "cycle": "month", "options": data{}}
	owner.do("quotes", selection, 200)
	const sync = "admin/catalog/sync"
	write("1500", 0, true)
	owner.do(sync, req, 200)
	owner.do("quotes", selection, 409)
	requireSQL(t, db, `SELECT sold_out AND cost_changed AND source_data->'costs'->>'month'='1500' AND status='published' FROM ds_panel.products`)
	write("1600", 5, false)
	owner.do(sync, req, 200)
	owner.do("quotes", selection, 409)
	reply.Store(`{"items":[]}`)
	owner.do(sync, req, 200)
	owner.do("quotes", selection, 409)
	write("1700", 3, true)
	owner.do(sync, req, 200)
	if owner.do("quotes", selection, 200)["quote"].(data)["snapshot"].(data)["amountMinor"] != "2000" {
		t.Fatal("local price changed")
	}
	rev := read()["revision"]
	reply.Store(`{"items":null}`)
	for range 7 {
		owner.do(sync, req, 502)
	}
	d := read()
	if d["revision"] != rev || len(d["history"].([]any)) != 10 || d["history"].([]any)[0].(data)["success"] != false {
		t.Fatal("bad failure handling")
	}
	owner.do("quotes", selection, 200)
}
