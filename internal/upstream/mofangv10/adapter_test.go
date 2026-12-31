package mofangv10

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

func TestConsole(t *testing.T) {
	ctx := t.Context()
	secret, op, token := rand.Text(), rand.Text(), rand.Text()
	var logins, renewals, pays atomic.Int32
	var forbidden atomic.Bool
	var module atomic.Value
	module.Store("idcsmart_common")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if r.Method == "POST" && json.NewDecoder(r.Body).Decode(&b) != nil {
			t.Error("missing body")
		}
		if r.URL.Path == "/api/v1/auth" {
			if b["username"] != "演示" || b["password"] != secret {
				t.Error("login")
			}
			logins.Add(1)
			fmt.Fprintf(w, `{"status":200,"data":{"jwt":%q}}`, token)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/console/v1/") || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong console authentication")
		}
		if logins.Load() == 1 {
			fmt.Fprint(w, `{"status":401}`)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
		case "/product/group/first":
			fmt.Fprint(w, `{"data":{"list":[{"id":1,"name":"产品"}]}}`)
		case "/product/group/second":
			if r.URL.Query().Get("id") != "1" {
				t.Error("group id")
			}
			fmt.Fprint(w, `{"data":{"list":[{"id":2,"name":"示例分组"}]}}`)
		case "/product":
			if r.URL.Query().Get("limit") != "100" {
				t.Error("page limit")
			}
			if r.URL.Query().Get("page") == "1" {
				fmt.Fprint(w, `{"data":{"count":3,"list":[{"id":3,"product_group_id":2,"name":"示例","description":"<p>内存：2GB</p>","stock_control":0},{"id":4,"name":"有限","stock_control":1,"qty":4,"yearly":"4.56","module":"remf_finance_common"}]}}`)
			} else {
				fmt.Fprint(w, `{"data":{"count":3,"list":[{"id":5,"name":"隐藏","hidden":1,"qty":10,"monthly":"1"}]}}`)
			}
		case "/product/3":
			fmt.Fprint(w, `{"data":{"product":{"id":3,"module":"idcsmart_common","monthly":1.23}}}`)
		case "/idcsmart_common/product/3/configoption":
			fmt.Fprint(w, `{"data":{"billing_cycles":[{"billing_cycle":"季付","price":3.45},{"duration":1,"duration_unit":"year","price":5.67}],"images":[{"name":"测试镜像"}]}}`)
		case "/product/4":
			fmt.Fprint(w, `{"data":{}}`)
		case "/product/4/remf_finance_common/order_page":
			fmt.Fprint(w, `{"data":{"quarterly":"2.34"}}`)
		case "/product/settle":
			if b["product_id"] != "3" || b["qty"] != float64(1) || b["config_options"] == nil {
				t.Error("settle fields")
			}
			fmt.Fprint(w, `{"status":200,"data":{"order_id":14,"status":"Unpaid"}}`)
		case "/pay":
			if b["id"] != "14" || b["gateway"] != "credit" {
				t.Error("pay fields")
			}
			pays.Add(1)
			fmt.Fprint(w, `{"status":200,"code":"Paid"}`)
		case "/order/14":
			fmt.Fprint(w, `{"data":{"hosts":[{"id":9}]}}`)
		case "/host/9":
			fmt.Fprintf(w, `{"data":{"host":{"module":%q,"status":"Active","due_time":2000000000}}}`, module.Load())
		case "/host/9/renew":
			if r.Method == "GET" {
				fmt.Fprintf(w, `{"data":{"renew_forbidden":%t,"billing_cycles":[{"billing_cycle":"月付"},{"billing_cycle":"季付"}]}}`, forbidden.Load())
				return
			}
			if b["billing_cycle"] != "季付" || b["client_operate_password"] != op {
				t.Error("renew fields")
			}
			renewals.Add(1)
			fmt.Fprint(w, `{"status":200,"data":{"order_id":14}}`)
		case "/idcsmart_common/host/9/provision/hard_reboot":
			fmt.Fprint(w, `{"status":200}`)
		case "/mf_cloud/9/reinstall":
			if b["os_id"] != "6" || b["os_group"] != "7" || b["password"] != secret {
				t.Error("reinstall fields")
			}
			fmt.Fprint(w, `{"status":200}`)
		default:
			t.Error("unexpected route")
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := New(func(context.Context, string) (mofang.Account, error) {
		return mofang.Account{Config: mofang.Config{Username: "演示"}, Endpoint: platform.EndpointPolicy{ID: "test", BaseURL: srv.URL, Status: "enabled", AllowLocal: true}, Credentials: mofang.Credentials{APISecret: secret, OperatePassword: op}}, nil
	}, &platform.OutboundProxy{Environment: "demo"})
	items, err := a.ListCatalog(ctx, upstream.AccountRef{AccountID: "a"})
	if err != nil || len(items) != 3 {
		t.Fatalf("catalog: %v", err)
	}
	p := items[0]
	if p.Group != "示例分组" || p.Costs["month"] != "123" || p.Costs["quarter"] != "345" || p.Costs["year"] != "567" || p.Stock != -1 || !p.Available || p.MemoryMB != 2048 || strings.Contains(p.Description, "<") || len(p.Systems) != 1 {
		t.Errorf("item: %+v", p)
	}
	if items[1].Stock != 4 || items[1].Costs["quarter"] != "234" || items[2].Stock != 0 || items[2].Available {
		t.Error("availability")
	}
	ref := upstream.InstanceRef{AccountID: "a", RemoteID: "9"}
	res, err := a.Provision(ctx, upstream.ProvisionRequest{AccountID: "a", RemoteSKU: "3", Cycle: "month"})
	if upstream.NormalizeResult("provision", res, err, nil).Outcome != upstream.OutcomeSucceeded || res.RemoteID != "9" {
		t.Fatal("provision")
	}
	snap, err := a.SyncStatus(ctx, ref)
	if err != nil || snap.Status != "active" || snap.ExpiresAt.Unix() != 2000000000 {
		t.Fatal("host")
	}
	renew := upstream.RenewRequest{Instance: ref, CycleUnit: "quarter", PreviousExpiresAt: time.Unix(1900000000, 0)}
	forbidden.Store(true)
	res, _ = a.Renew(ctx, renew)
	if res.Outcome != upstream.OutcomeRejected || renewals.Load() != 0 {
		t.Fatal("forbidden renewal")
	}
	forbidden.Store(false)
	res, err = a.Renew(ctx, renew)
	if upstream.NormalizeResult("renew", res, err, &renew.PreviousExpiresAt).Outcome != upstream.OutcomeSucceeded || pays.Load() != 2 {
		t.Fatal("renewal")
	}
	renew.PreviousExpiresAt = *snap.ExpiresAt
	res, _ = a.Renew(ctx, renew)
	if res.Outcome != upstream.OutcomePending || res.RemoteTaskID != "14" {
		t.Fatal("unchanged expiration")
	}
	res, err = a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: "hard_reboot"})
	if upstream.NormalizeResult("power", res, err, nil).Outcome != upstream.OutcomeSucceeded {
		t.Fatal("power")
	}
	module.Store("mf_cloud")
	res, err = a.Reinstall(ctx, upstream.ReinstallRequest{Instance: ref, OSID: "6", OSGroup: "7", Password: secret})
	if upstream.NormalizeResult("reinstall", res, err, nil).Outcome != upstream.OutcomeSucceeded || logins.Load() != 2 {
		t.Fatal("reinstall or login cache")
	}
	module.Store("unknown")
	_, e0 := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: "off"})
	caps, _ := a.Capabilities(ctx, upstream.AccountRef{})
	_, e1 := a.Suspend(ctx, upstream.SuspendRequest{})
	_, e2 := a.Resume(ctx, upstream.ResumeRequest{})
	_, e3 := a.Terminate(ctx, upstream.TerminateRequest{})
	_, e4 := a.LookupOperation(ctx, upstream.OperationRef{})
	if caps.Terminate || caps.Suspend || caps.Resume || caps.AsyncQuery || !caps.Power || !caps.Reinstall {
		t.Fatal("capabilities")
	}
	for _, e := range []error{e0, e1, e2, e3, e4} {
		if !errors.Is(e, upstream.ErrUnsupported) {
			t.Error("unsupported operation")
		}
	}
}
