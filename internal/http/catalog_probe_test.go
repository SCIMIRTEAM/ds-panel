package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lockedLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestCatalogPullFailurePersistenceAndLogRedaction(t *testing.T) {
	owner, db := installed(t)
	secretVal := "mf-api-secret-9f8e7d"
	jwtVal := "eyJhbGciOiJIUzI1NiJ9.secret-jwt-payload"
	var failMode atomic.Int32 // 0=ok, 1=http502, 2=slow timeout

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zjmf_api_login":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["password"] != secretVal {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"status":200,"jwt":%q}`, jwtVal)
		case "/cart/all":
			fmt.Fprint(w, `{"status":200,"first_group":[{"id":1,"name":"云服务器"},{"id":2,"name":"独立服务"}]}`)
		case "/cart/index":
			if r.URL.Query().Get("gid") == "2" {
				switch failMode.Load() {
				case 1:
					w.WriteHeader(http.StatusBadGateway)
					fmt.Fprint(w, `RESPBODY_SECRET password=topsecret `+jwtVal)
					return
				case 2:
					time.Sleep(4500 * time.Millisecond)
				}
				fmt.Fprint(w, `{"status":200,"products":null}`)
				return
			}
			fmt.Fprint(w, `{"status":200,"products":[{"id":11,"name":"入门云机","billingcycle":"monthly","product_price":"20.00"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	owner.do("admin/upstreams/endpoints", data{"id": "mf-local", "name": "魔方本地", "baseUrl": srv.URL, "status": "enabled", "allowLocal": true}, 200)
	accID := owner.do("admin/upstreams", data{
		"name": "魔方目录账号", "pluginId": "mofang-finance", "status": "enabled", "endpointId": "mf-local",
		"username": "member1", "apiSecret": secretVal, "apiMode": "legacy", "timeoutSeconds": 15,
	}, 200)["id"].(string)
	req := data{"accountId": accID}
	pullPath := "admin/catalog?accountId=" + accID

	owner.do("admin/catalog/pull", req, 200)
	dir := owner.do(pullPath, nil, 200)["directory"].(data)
	if dir["lastError"] != nil || len(dir["items"].([]any)) != 1 {
		t.Fatalf("initial pull expected cached item and no error, got %v", dir["lastError"])
	}
	rev := dir["revision"].(string)

	buf := &lockedLogBuf{}
	prevOut := log.Writer()
	log.SetOutput(buf)
	defer log.SetOutput(prevOut)

	failMode.Store(1)
	res := owner.do("admin/catalog/pull", req, 502)
	if res["error"] != "catalog_failed" || res["message"] != "上游返回无法识别" {
		t.Fatalf("unexpected pull failure body: %v", res)
	}
	logText := buf.String()
	var ownLines []string
	for _, line := range strings.Split(logText, "\n") {
		if strings.Contains(line, "account="+accID) {
			ownLines = append(ownLines, line)
		}
	}
	if len(ownLines) == 0 {
		t.Fatalf("expected sanitized log line for account, got log: %q", logText)
	}
	joined := strings.Join(ownLines, "\n")
	for _, want := range []string{"stage=groups", "category=upstream_unrecognized", "http_status=502"} {
		if !strings.Contains(joined, want) {
			t.Errorf("log missing %s: %s", want, joined)
		}
	}
	for _, forbidden := range []string{secretVal, jwtVal, "RESPBODY_SECRET", "topsecret", "gid=", srv.URL, "/cart/index"} {
		if strings.Contains(logText, forbidden) {
			t.Errorf("sensitive or unredacted fragment %q leaked in logs", forbidden)
		}
	}

	// Refreshing reads the persisted failure and keeps the previous complete cache.
	dir = owner.do(pullPath, nil, 200)["directory"].(data)
	lastErr := dir["lastError"].(data)
	if lastErr["message"] != "上游返回无法识别" || lastErr["code"] != "upstream_unrecognized" || lastErr["stage"] != "groups" {
		t.Fatalf("persisted lastError mismatch: %v", lastErr)
	}
	if dir["revision"] != rev || len(dir["items"].([]any)) != 1 {
		t.Fatal("failed group overwrote previous complete catalog cache")
	}
	rawDir, _ := json.Marshal(dir)
	if bytes.Contains(rawDir, []byte(secretVal)) || bytes.Contains(rawDir, []byte(jwtVal)) {
		t.Fatal("directory leaked credential material")
	}
	list := owner.do("admin/upstreams", nil, 200)
	foundCardErr := false
	for _, row := range list["upstreams"].([]any) {
		u := row.(data)
		if u["id"] == accID {
			if le, ok := u["lastCatalogError"].(data); ok && le["message"] == "上游返回无法识别" {
				foundCardErr = true
			}
		}
	}
	if !foundCardErr {
		t.Fatal("upstreams list did not expose persisted lastCatalogError")
	}
	requireSQL(t, db, `SELECT last_error_code='upstream_unrecognized' AND last_error_stage='groups' AND last_error_status=502 AND last_error_at IS NOT NULL FROM ds_panel.upstream_catalogs WHERE account_id='`+accID+`'`)

	// Sync failure also logs the specific reason in history rows.
	owner.do("admin/catalog/sync", req, 502)
	dir = owner.do(pullPath, nil, 200)["directory"].(data)
	hist := dir["history"].([]any)[0].(data)
	if hist["success"] != false || hist["error"] != "上游返回无法识别" || hist["errorCode"] != "upstream_unrecognized" {
		t.Fatalf("sync history missing specific reason: %v", hist)
	}

	// Per-account request timeout is reported as a timeout, not a generic failure.
	failMode.Store(2)
	execTest(t, db, `UPDATE ds_panel.upstream_accounts SET config=jsonb_set(config,'{timeoutSeconds}','3') WHERE id='`+accID+`'`)
	res = owner.do("admin/catalog/pull", req, 502)
	if res["message"] != "请求超时" || res["category"] != upstreamCatTimeout() {
		t.Fatalf("expected timeout reason, got %v", res)
	}
	dir = owner.do(pullPath, nil, 200)["directory"].(data)
	if dir["lastError"].(data)["message"] != "请求超时" {
		t.Fatalf("persisted timeout mismatch: %v", dir["lastError"])
	}

	// A later full success clears the stored error.
	failMode.Store(0)
	owner.do("admin/catalog/pull", req, 200)
	dir = owner.do(pullPath, nil, 200)["directory"].(data)
	if dir["lastError"] != nil {
		t.Fatalf("success did not clear lastError: %v", dir["lastError"])
	}
	requireSQL(t, db, `SELECT last_error_code IS NULL AND last_error_at IS NULL FROM ds_panel.upstream_catalogs WHERE account_id='`+accID+`'`)
}

func upstreamCatTimeout() string { return "timeout" }

func TestUpstreamConnectionTestEndpoint(t *testing.T) {
	owner, db := installed(t)
	goodSecret := "good-api-secret-123"
	badSecret := "wrong-api-secret-999"
	var mode atomic.Int32 // 0=ok, 1=all html, 2=bad products type
	var mutations, configCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode.Load() == 1 {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><html><body>web portal</body></html>`)
			return
		}
		switch r.URL.Path {
		case "/zjmf_api_login":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["username"] != "memberA" || body["password"] != goodSecret {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"status":401}`)
				return
			}
			fmt.Fprint(w, `{"status":200,"jwt":"probe-jwt-token"}`)
		case "/cart/all":
			fmt.Fprint(w, `{"status":200,"products":[{"id":1,"name":"云"},{"id":2,"name":"空组"},{"id":3,"name":"物理机"}]}`)
		case "/cart/index":
			gid := r.URL.Query().Get("gid")
			if mode.Load() == 2 && gid == "2" {
				fmt.Fprint(w, `{"status":200,"products":"not-a-list"}`)
				return
			}
			switch gid {
			case "1":
				fmt.Fprint(w, `{"status":200,"products":[{"id":101,"name":"P1","monthly":"10"},{"id":102,"name":"P2","monthly":"20"}]}`)
			case "2":
				fmt.Fprint(w, `{"status":200,"products":null}`)
			case "3":
				fmt.Fprint(w, `{"status":200,"products":[{"id":301,"name":"P3","monthly":"30"}]}`)
			default:
				http.NotFound(w, r)
			}
		case "/cart/get_product_config":
			configCalls.Add(1)
			fmt.Fprint(w, `{"status":200,"data":{}}`)
		default:
			if r.Method != http.MethodGet {
				mutations.Add(1)
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/catalog" || r.Header.Get("Authorization") != "Bearer rest-secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"items":[{"remoteSku":"r1","name":"R1","group":"G1","stock":-1,"available":true,"costs":{"monthly":"100"}}]}`)
	}))
	defer restSrv.Close()

	owner.do("admin/upstreams/endpoints", data{"id": "probe-ep", "name": "测试端点", "baseUrl": srv.URL, "status": "enabled", "allowLocal": true}, 200)
	owner.do("admin/upstreams/endpoints", data{"id": "probe-rest-ep", "name": "REST端点", "baseUrl": restSrv.URL, "status": "enabled", "allowLocal": true}, 200)
	saved := owner.do("admin/upstreams", data{
		"name": "已存财务账号", "pluginId": "mofang-finance", "status": "enabled", "endpointId": "probe-ep",
		"username": "memberA", "apiSecret": goodSecret, "apiMode": "legacy", "timeoutSeconds": 15,
	}, 200)
	savedID := saved["id"].(string)
	beforeCount := 0
	_ = db.QueryRow(`SELECT count(*) FROM ds_panel.upstream_accounts`).Scan(&beforeCount)

	baseBody := func() data {
		return data{
			"pluginId": "mofang-finance", "endpointId": "probe-ep", "username": "memberA",
			"apiMode": "legacy", "timeoutSeconds": 15,
		}
	}

	// Reauth rule matches credential save: non-empty new secret requires recent auth.
	execTest(t, db, `UPDATE ds_panel.sessions SET reauthenticated_at=now()-interval '10 minutes' WHERE user_id=$1`, owner.id)
	withNewSecret := baseBody()
	withNewSecret["apiSecret"] = goodSecret
	if owner.do("admin/upstreams/test", withNewSecret, 403)["error"] != "reauth_required" {
		t.Fatal("expected reauth_required for new secret")
	}

	// Blank secret on an existing account uses saved secret without reauth.
	editTest := baseBody()
	editTest["id"] = savedID
	editTest["apiSecret"] = ""
	res := owner.do("admin/upstreams/test", editTest, 200)
	if res["ok"] != true || res["groups"] != float64(3) || res["products"] != float64(3) {
		t.Fatalf("saved secret probe failed: %v", res)
	}

	owner.fresh()
	// Unsaved form values succeed without persisting an account.
	unsaved := baseBody()
	unsaved["apiSecret"] = goodSecret
	res = owner.do("admin/upstreams/test", unsaved, 200)
	if res["ok"] != true || res["groups"] != float64(3) || res["products"] != float64(3) {
		t.Fatalf("unsaved probe failed: %v", res)
	}
	afterCount := 0
	_ = db.QueryRow(`SELECT count(*) FROM ds_panel.upstream_accounts`).Scan(&afterCount)
	if afterCount != beforeCount {
		t.Fatalf("test connection persisted account: before=%d after=%d", beforeCount, afterCount)
	}

	// Blank secret without any saved account fails as auth failure.
	noSecret := baseBody()
	res = owner.do("admin/upstreams/test", noSecret, 200)
	if res["ok"] != false || res["message"] != "登录失败" {
		t.Fatalf("missing secret expected 登录失败, got %v", res)
	}
	wrongSecret := baseBody()
	wrongSecret["apiSecret"] = badSecret
	res = owner.do("admin/upstreams/test", wrongSecret, 200)
	if res["ok"] != false || res["message"] != "登录失败" {
		t.Fatalf("wrong secret expected 登录失败, got %v", res)
	}

	mode.Store(1)
	res = owner.do("admin/upstreams/test", baseBodyWithSecret(goodSecret), 200)
	if res["ok"] != false || res["message"] != "接口地址不对" {
		t.Fatalf("html site expected 接口地址不对, got %v", res)
	}
	mode.Store(2)
	res = owner.do("admin/upstreams/test", baseBodyWithSecret(goodSecret), 200)
	if res["ok"] != false || res["message"] != "上游返回无法识别" {
		t.Fatalf("bad products expected 上游返回无法识别, got %v", res)
	}
	mode.Store(0)

	// Generic REST test connection success and auth failure.
	restOK := data{
		"pluginId": "generic-rest", "endpointId": "probe-rest-ep", "apiSecret": "rest-secret-token",
		"rest": data{"cycleMap": data{"month": "monthly"}},
	}
	res = owner.do("admin/upstreams/test", restOK, 200)
	if res["ok"] != true || res["groups"] != float64(1) || res["products"] != float64(1) {
		t.Fatalf("generic rest probe failed: %v", res)
	}
	restBad := data{
		"pluginId": "generic-rest", "endpointId": "probe-rest-ep", "apiSecret": "bad-rest-token",
		"rest": data{"cycleMap": data{"month": "monthly"}},
	}
	res = owner.do("admin/upstreams/test", restBad, 200)
	if res["ok"] != false || res["message"] != "登录失败" {
		t.Fatalf("generic rest bad secret expected 登录失败, got %v", res)
	}

	// Missing permission and no data writes.
	buyer := owner.member("catalogshopper")
	buyer.do("admin/upstreams/test", unsaved, 403)
	if mutations.Load() != 0 || configCalls.Load() != 0 {
		t.Fatalf("test connection triggered writes/config fetches: mutations=%d config=%d", mutations.Load(), configCalls.Load())
	}
}

func baseBodyWithSecret(secret string) data {
	return data{
		"pluginId": "mofang-finance", "endpointId": "probe-ep", "username": "memberA",
		"apiMode": "legacy", "timeoutSeconds": 15, "apiSecret": secret,
	}
}
