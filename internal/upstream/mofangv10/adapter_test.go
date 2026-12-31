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
	"sync"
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

	_, e4 := a.LookupOperation(ctx, upstream.OperationRef{})
	if !caps.TerminationRequest || caps.Terminate || caps.Suspend || caps.Resume || caps.AsyncQuery || !caps.Power || !caps.Reinstall {
		t.Fatal("capabilities")
	}
	for _, e := range []error{e0, e1, e2, e4} {
		if !errors.Is(e, upstream.ErrUnsupported) {
			t.Error("unsupported operation")
		}
	}
}

func TestV10GatewayRenewModesCheckpointsAndTerminationRequest(t *testing.T) {
	ctx := t.Context()
	secret, op, token := rand.Text(), rand.Text(), rand.Text()
	var logins, settles, pays, renews, refunds atomic.Int32
	var customGateway, operatePass, hostStatus, refundGetMode, refundPostMode, renewMode, payMode atomic.Value
	customGateway.Store("wallet_v2")
	operatePass.Store(op)
	hostStatus.Store("Active")
	refundGetMode.Store("none")
	refundPostMode.Store("ok")
	renewMode.Store("direct_advanced")
	payMode.Store("ok")
	var dueTime atomic.Int64
	dueTime.Store(2000000000)
	var lastGateway string
	var lastRefundBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if r.Method == "POST" {
			_ = json.NewDecoder(r.Body).Decode(&b)
		}
		if r.URL.Path == "/api/v1/auth" {
			time.Sleep(10 * time.Millisecond)
			logins.Add(1)
			fmt.Fprintf(w, `{"status":"success","data":{"jwt":%q}}`, token)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, "/console/v1") {
		case "/product/settle":
			settles.Add(1)
			fmt.Fprint(w, `{"status":"200","data":{"order_id":31,"status":"Unpaid"}}`)
		case "/pay":
			pays.Add(1)
			lastGateway, _ = b["gateway"].(string)
			if payMode.Load().(string) == "html" {
				fmt.Fprintf(w, `<html><body>err %s %s</body></html>`, secret, op)
				return
			}
			fmt.Fprint(w, `{"status":"success","code":"Paid"}`)
		case "/order/31":
			fmt.Fprint(w, `{"status":200,"data":{"status":"Paid","hosts":[{"id":9}]}}`)
		case "/host/9":
			fmt.Fprintf(w, `{"status":200,"data":{"host":{"status":%q,"due_time":%d}}}`, hostStatus.Load().(string), dueTime.Load())
		case "/host/9/renew":
			if r.Method == "GET" {
				fmt.Fprint(w, `{"status":200,"data":{"billing_cycles":[{"billing_cycle":"monthly"}]}}`)
				return
			}
			renews.Add(1)
			switch renewMode.Load().(string) {
			case "direct_advanced":
				dueTime.Store(2100000000)
				fmt.Fprint(w, `{"status":200,"data":{}}`)
			case "direct_unchanged":
				fmt.Fprint(w, `{"status":200,"data":{}}`)
			case "with_order":
				dueTime.Store(2200000000)
				fmt.Fprint(w, `{"status":200,"data":{"order_id":32}}`)
			}
		case "/refund/host/9/refund":
			switch refundGetMode.Load().(string) {
			case "404":
				http.NotFound(w, r)
			case "pending":
				fmt.Fprint(w, `{"status":200,"data":{"refund_record":{"status":"Pending"}}}`)
			default:
				fmt.Fprint(w, `{"status":200,"data":{"refund_record":null}}`)
			}
		case "/refund":
			refunds.Add(1)
			lastRefundBody = b
			switch refundPostMode.Load().(string) {
			case "404":
				http.NotFound(w, r)
			case "need_verify":
				fmt.Fprintf(w, `{"status":200,"data":{"need_security_verify":true,"secret":%q}}`, op)
			default:
				fmt.Fprint(w, `{"status":200,"data":{"id":701}}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := New(func(context.Context, string) (mofang.Account, error) {
		return mofang.Account{
			Config:      mofang.Config{Username: "演示", Gateway: customGateway.Load().(string)},
			Endpoint:    platform.EndpointPolicy{ID: "v10", BaseURL: srv.URL, Status: "enabled", AllowLocal: true},
			Credentials: mofang.Credentials{APISecret: secret, OperatePassword: operatePass.Load().(string)},
		}, nil
	}, &platform.OutboundProxy{Environment: "demo"})

	// 1. Concurrent login singleflight.
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "a", RemoteID: "9"}); err != nil {
				t.Errorf("concurrent sync: %v", err)
			}
		})
	}
	wg.Wait()
	if logins.Load() != 1 {
		t.Fatalf("expected 1 login, got %d", logins.Load())
	}

	// 2. Provision with custom gateway + checkpoint recovery after HTML pay response (no duplicate settle/pay).
	var saved mofang.Checkpoint
	cpCtx := func() context.Context {
		return mofang.WithCheckpoint(ctx, saved, func(_ context.Context, next mofang.Checkpoint) error {
			saved = next
			return nil
		})
	}
	payMode.Store("html")
	res, err := a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "a", RemoteSKU: "3", Cycle: "month"})
	if err != nil || res.Outcome != upstream.OutcomePending || saved.Step != "paying" || lastGateway != "wallet_v2" {
		t.Fatalf("v10 pay html: res=%+v err=%v saved=%+v gw=%q", res, err, saved, lastGateway)
	}
	payMode.Store("ok")
	res, err = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "a", RemoteSKU: "3", Cycle: "month"})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || settles.Load() != 1 || pays.Load() != 1 {
		t.Fatalf("v10 resume: res=%+v err=%v settles=%d pays=%d", res, err, settles.Load(), pays.Load())
	}

	// 3. Renew outcome A: no order_id -> skips /pay, checks due_time advanced.
	saved = mofang.Checkpoint{}
	prev := time.Unix(2000000000, 0)
	renewReq := upstream.RenewRequest{Instance: upstream.InstanceRef{AccountID: "a", RemoteID: "9"}, CycleUnit: "month", PreviousExpiresAt: prev}
	res, err = a.Renew(cpCtx(), renewReq)
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || res.ExpiresAt.Unix() != 2100000000 || pays.Load() != 1 {
		t.Fatalf("direct renew advanced: res=%+v err=%v pays=%d", res, err, pays.Load())
	}
	// Direct renew when due_time did not advance stays uncertain and retry does not re-POST renew.
	saved = mofang.Checkpoint{}
	renewMode.Store("direct_unchanged")
	renews.Store(0)
	renewReq.PreviousExpiresAt = time.Unix(2100000000, 0)
	res, _ = a.Renew(cpCtx(), renewReq)
	if res.Outcome != upstream.OutcomeUnknown || renews.Load() != 1 || pays.Load() != 1 {
		t.Fatalf("direct renew unchanged: res=%+v renews=%d pays=%d", res, renews.Load(), pays.Load())
	}
	dueTime.Store(2150000000)
	res, _ = a.Renew(cpCtx(), renewReq)
	if res.Outcome != upstream.OutcomeSucceeded || renews.Load() != 1 || pays.Load() != 1 {
		t.Fatalf("direct renew recovery: res=%+v renews=%d pays=%d", res, renews.Load(), pays.Load())
	}

	// 4. Renew outcome B: returns order_id -> pays with custom gateway (and default credit when empty).
	saved = mofang.Checkpoint{}
	renewMode.Store("with_order")
	customGateway.Store("")
	renewReq.PreviousExpiresAt = time.Unix(2150000000, 0)
	res, err = a.Renew(cpCtx(), renewReq)
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || res.ExpiresAt.Unix() != 2200000000 || lastGateway != "credit" {
		t.Fatalf("order renew default gateway: res=%+v err=%v gw=%q", res, err, lastGateway)
	}

	// 5. Termination request: plugin 404 -> ErrUnsupported.
	saved = mofang.Checkpoint{}
	refundGetMode.Store("404")
	termReq := upstream.TerminateRequest{Instance: upstream.InstanceRef{AccountID: "a", RemoteID: "9"}, ReasonCode: "admin_terminate"}
	if _, err := a.Terminate(cpCtx(), termReq); !errors.Is(err, upstream.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on 404 plugin, got %v", err)
	}

	// 6. Termination request: existing pending skips POST /refund and returns pending.
	saved = mofang.Checkpoint{}
	refundGetMode.Store("pending")
	refunds.Store(0)
	res, err = a.Terminate(cpCtx(), termReq)
	if err != nil || res.Outcome != upstream.OutcomePending || refunds.Load() != 0 {
		t.Fatalf("existing pending should not duplicate POST: res=%+v err=%v refunds=%d", res, err, refunds.Load())
	}

	// 7. Termination request: need_security_verify is NOT treated as success and resets checkpoint.
	saved = mofang.Checkpoint{}
	refundGetMode.Store("none")
	refundPostMode.Store("need_verify")
	operatePass.Store("")
	res, err = a.Terminate(cpCtx(), termReq)
	if err != nil || res.Outcome != upstream.OutcomeRejected || res.ErrorCode != upstream.ErrUnauthorized || saved.Step != "" {
		t.Fatalf("need_security_verify: res=%+v err=%v saved=%+v", res, err, saved)
	}
	if _, hasMethod := lastRefundBody["security_verify_method"]; hasMethod {
		t.Fatalf("unexpected security_verify_method when operatePassword empty: %v", lastRefundBody)
	}
	rawRes, _ := json.Marshal(res)
	if strings.Contains(string(rawRes), op) || strings.Contains(string(rawRes), secret) {
		t.Fatal("secret leaked in termination result")
	}

	// 8. Termination request: with operate password -> sends host_id(int), type=Immediate, suspend_reason, security_verify_*.
	// Pending until upstream host actually becomes Deleted (Failed/Active remain pending).
	operatePass.Store(op)
	refundPostMode.Store("ok")
	refunds.Store(0)
	res, err = a.Terminate(cpCtx(), termReq)
	if err != nil || res.Outcome != upstream.OutcomePending || refunds.Load() != 1 {
		t.Fatalf("submit termination request: res=%+v err=%v refunds=%d", res, err, refunds.Load())
	}
	if lastRefundBody["host_id"] != float64(9) || lastRefundBody["type"] != "Immediate" ||
		lastRefundBody["suspend_reason"] != "admin_terminate" ||
		lastRefundBody["security_verify_method"] != "operate_password" ||
		lastRefundBody["security_verify_value"] != op {
		t.Fatalf("bad refund body: %v", lastRefundBody)
	}
	// Polling while host is Active or Failed keeps pending without re-submitting.
	for _, st := range []string{"Active", "Failed", "Fraud"} {
		hostStatus.Store(st)
		res, err = a.Terminate(cpCtx(), termReq)
		if err != nil || res.Outcome != upstream.OutcomePending || refunds.Load() != 1 {
			t.Fatalf("status %s must remain pending: res=%+v err=%v refunds=%d", st, res, err, refunds.Load())
		}
	}
	// Only when upstream confirms Deleted/Terminated does Terminate succeed.
	hostStatus.Store("Deleted")
	res, err = a.Terminate(cpCtx(), termReq)
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || res.RemoteID != "9" || refunds.Load() != 1 {
		t.Fatalf("confirmed termination failed: res=%+v err=%v refunds=%d", res, err, refunds.Load())
	}
}
