package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ds-panel/internal/upstream/mofang"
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
	requireSQL(t, db, `SELECT count(*)=2 FROM ds_panel.products WHERE source_sku IN ('2','3')`)
}
