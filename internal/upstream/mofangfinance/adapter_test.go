package mofangfinance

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

func fixture(t *testing.T, handler http.HandlerFunc) *Adapter {
	t.Helper()
	return fixtureSecret(t, "s3cret", handler)
}

func fixtureSecret(t *testing.T, secret string, handler http.HandlerFunc) *Adapter {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(func(context.Context, string) (mofang.Account, error) {
		return mofang.Account{Config: mofang.Config{Username: "demo", APIMode: "legacy"},
			Endpoint:    platform.EndpointPolicy{ID: "test", BaseURL: srv.URL, Status: "enabled", AllowLocal: true},
			Credentials: mofang.Credentials{APISecret: secret}}, nil
	}, &platform.OutboundProxy{Environment: "demo"})
}

func TestMemberAPI(t *testing.T) {
	ctx := t.Context()
	const token = "jwt-token"
	var logins, authed, pays, carts atomic.Int32
	var renewBody map[string]any
	a := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zjmf_api_login" {
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["username"] != "demo" || b["password"] != "s3cret" {
				t.Error("login credentials")
			}
			if r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/" {
				t.Error("origin and referer are required")
			}
			logins.Add(1)
			fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
			return
		}
		if r.Header.Get("Authorization") != "JWT "+token {
			t.Error("missing authorization")
		}
		if authed.Add(1) == 1 {
			w.WriteHeader(401) // one replay after re-login
			return
		}
		switch r.URL.Path {
		case "/host/details":
			if r.URL.Query().Get("host_id") != "9" {
				t.Error("wrong host")
			}
			fmt.Fprint(w, `{"status":200,"data":{"host_data":{"id":9,"domainstatus":"Active","nextduedate":"2000000000"}}}`)
		case "/provision/default":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if fmt.Sprint(b["id"]) != "9" || b["func"] != "on" || b["is_api"] != float64(1) {
				t.Errorf("control fields: %v", b)
			}
			fmt.Fprint(w, `{"status":"success"}`) // some panels answer a string status
		case "/host/renew":
			json.NewDecoder(r.Body).Decode(&renewBody)
			fmt.Fprint(w, `{"status":200,"data":{"invoiceid":21}}`)
		case "/apply_credit":
			pays.Add(1)
			fmt.Fprint(w, `{"status":200}`)
		case "/host/list":
			fmt.Fprint(w, `{"status":200,"data":{"list":[{"id":9,"invoice_id":21,"productid":4,"domainstatus":"Active"}],"count":1}}`)
		case "/cart/add_to_shop", "/cart/settle":
			carts.Add(1)
			fmt.Fprint(w, `{"status":200}`)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	ref := upstream.InstanceRef{AccountID: "a", RemoteID: "9"}
	snap, err := a.SyncStatus(ctx, ref)
	if err != nil || snap.Status != upstream.StatusActive || snap.ExpiresAt.Unix() != 2000000000 {
		t.Fatalf("status: %+v %v", snap, err)
	}
	res, err := a.Power(ctx, upstream.PowerRequest{Instance: ref, Action: "on"})
	if err != nil || upstream.NormalizeResult("power", res, err, nil).Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("power: %+v %v", res, err)
	}
	prev := time.Unix(1900000000, 0)
	res, err = a.Renew(ctx, upstream.RenewRequest{Instance: ref, CycleUnit: "year", PreviousExpiresAt: prev})
	if err != nil || upstream.NormalizeResult("renew", res, err, &prev).Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("renew: %+v %v", res, err)
	}
	if renewBody["billingcycles"] != "annually" || fmt.Sprint(renewBody["hostid"]) != "9" {
		t.Errorf("renew must send billingcycles: %v", renewBody)
	}
	if logins.Load() != 2 {
		t.Errorf("expected one re-login after 401, got %d", logins.Load())
	}
	caps, _ := a.Capabilities(ctx, upstream.AccountRef{})
	if !caps.AsyncQuery || caps.Suspend || caps.Resume || caps.Terminate || caps.Idempotent {
		t.Errorf("capabilities: %+v", caps)
	}
	// A lost settle answer must never order again.
	cp := checkpoint{Kind: "order", PID: "4", Cycle: "monthly", Settled: true}
	res, err = a.LookupOperation(ctx, upstream.OperationRef{AccountID: "a", RemoteTaskID: encodeCheckpoint(cp)})
	if err != nil || res.Outcome != upstream.OutcomeUnknown || carts.Load() != 0 {
		t.Errorf("settle guard: %+v %v carts=%d", res, err, carts.Load())
	}
	if _, err := a.Suspend(ctx, upstream.SuspendRequest{}); err != upstream.ErrUnsupported {
		t.Error("suspend must be unsupported")
	}
}

func TestSingleFlightLogin(t *testing.T) {
	var logins atomic.Int32
	a := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/zjmf_api_login" {
			logins.Add(1)
			time.Sleep(20 * time.Millisecond)
			fmt.Fprint(w, `{"status":200,"jwt":"tok"}`)
			return
		}
		fmt.Fprint(w, `{"status":200,"data":{"host_data":{"domainstatus":"Active","nextduedate":"2000000000"}}}`)
	})
	done := make(chan struct{})
	for range 8 {
		go func() {
			defer func() { done <- struct{}{} }()
			a.SyncStatus(t.Context(), upstream.InstanceRef{AccountID: "a", RemoteID: "9"})
		}()
	}
	for range 8 {
		<-done
	}
	if logins.Load() != 1 {
		t.Errorf("concurrent callers must share one login, got %d", logins.Load())
	}
}

func TestCheckpointAndParsing(t *testing.T) {
	cp := checkpoint{Kind: "order", Invoice: "13", PID: "4", Cycle: "monthly", Hostname: "node-1", Settled: true, Verified: true}
	got, ok := decodeCheckpoint(encodeCheckpoint(cp))
	if !ok || got != cp {
		t.Fatalf("checkpoint round trip: %+v %v", got, ok)
	}
	if _, ok := decodeCheckpoint("nonsense"); ok {
		t.Error("unknown task id must not decode")
	}
	var m money
	for in, want := range map[string]int64{`"12.30"`: 1230, "12.3": 1230, `""`: 0, "null": 0} {
		if err := m.UnmarshalJSON([]byte(in)); err != nil || int64(m) != want {
			t.Errorf("money %s => %d (%v), want %d", in, int64(m), err, want)
		}
	}
	for _, k := range []string{"password", "api_secret", "jwt", "token"} {
		if !sensitiveKey(k) {
			t.Errorf("%s must be redacted", k)
		}
	}
	if cycleName("month") != "monthly" || cycleName("year") != "annually" || cycleName("week") != "" {
		t.Error("cycle mapping")
	}
	if imageID("12", "CentOS^CentOS-7.6.1810-x64") != "12|CentOS^CentOS-7.6.1810-x64" || imageID("12|CentOS^CentOS-7.6.1810-x64", "x") != "12|CentOS^CentOS-7.6.1810-x64" {
		t.Error("image id parsing")
	}
	if !strings.Contains(encodeCheckpoint(checkpoint{Kind: "order"}), "k=order") {
		t.Error("checkpoint encoding")
	}
}

func TestSingleflightAuthStatusAndOriginHeaders(t *testing.T) {
	ctx := t.Context()
	secret, token := rand.Text(), rand.Text()
	var logins, reads, writes atomic.Int32
	var forceAuthFail atomic.Int32 // 0=ok, 1=http401 once, 2=business401 always, 3=http401 always
	a := fixtureSecret(t, secret, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "http://"+r.Host || r.Referer() != "http://"+r.Host+"/" {
			t.Errorf("missing Origin/Referer on %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Path == "/zjmf_api_login" {
			time.Sleep(15 * time.Millisecond)
			n := logins.Add(1)
			fmt.Fprintf(w, `{"status":"success","jwt":"%s-%d"}`, token, n)
			return
		}
		switch forceAuthFail.Load() {
		case 1:
			if forceAuthFail.CompareAndSwap(1, 0) {
				w.WriteHeader(401)
				return
			}
		case 2:
			fmt.Fprint(w, `{"status":401}`)
			return
		case 3:
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/host/details":
			reads.Add(1)
			status := `"200"`
			if reads.Load()%2 == 0 {
				status = `"success"`
			}
			fmt.Fprintf(w, `{"status":%s,"data":{"host_data":{"domainstatus":"Active","nextduedate":"2000000000"}}}`, status)
		case "/provision/default":
			writes.Add(1)
			fmt.Fprint(w, `{"status":"success"}`)
		default:
			http.NotFound(w, r)
		}
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			snap, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"})
			if err != nil || snap.Status != upstream.StatusActive {
				t.Errorf("concurrent SyncStatus: %v %+v", err, snap)
			}
		})
	}
	wg.Wait()
	if logins.Load() != 1 {
		t.Fatalf("concurrent login ran %d times, want 1", logins.Load())
	}
	// Single HTTP 401 refreshes once and retries once.
	forceAuthFail.Store(1)
	if snap, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}); err != nil || snap.Status != upstream.StatusActive {
		t.Fatalf("401 single retry failed: %v %+v", err, snap)
	}
	if logins.Load() != 2 {
		t.Fatalf("expected 2 logins after one 401, got %d", logins.Load())
	}
	// Persistent HTTP 401 only retries once (1 re-login) and fails.
	forceAuthFail.Store(3)
	beforeLogins := logins.Load()
	if _, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}); err == nil {
		t.Fatal("expected auth failure on repeated 401")
	}
	if logins.Load()-beforeLogins != 1 {
		t.Fatalf("expected exactly 1 relogin on persistent 401, got %d", logins.Load()-beforeLogins)
	}
	// Business 401 on a write is never reported as success.
	forceAuthFail.Store(0)
	if _, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}); err != nil {
		t.Fatal(err)
	}
	forceAuthFail.Store(2)
	res, err := a.Power(ctx, upstream.PowerRequest{Instance: upstream.InstanceRef{AccountID: "sf", RemoteID: "9"}, Action: "on"})
	if err != nil || res.Outcome == upstream.OutcomeSucceeded {
		t.Fatalf("business 401 on write must not succeed: res=%+v err=%v", res, err)
	}
}

func TestCheckpointsRecoveryImageReinstallAndRedaction(t *testing.T) {
	ctx := t.Context()
	secret, token := rand.Text(), rand.Text()
	rootPass := "RootPass123"
	var addCalls, settleCalls, payCalls, renewCalls atomic.Int32
	var failStage atomic.Value
	failStage.Store("")
	var capturedHost, capturedSubOpt, capturedReinstallOS string

	a := fixtureSecret(t, secret, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if r.Method == "POST" {
			_ = json.NewDecoder(r.Body).Decode(&b)
		}
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprintf(w, `{"status":200,"jwt":%q}`, token)
		case "/cart/get_product_config":
			http.NotFound(w, r)
		case "/cart/add_to_shop":
			addCalls.Add(1)
			capturedHost, _ = b["host"].(string)
			if cfg, ok := b["configoption"].(map[string]any); ok {
				capturedSubOpt, _ = cfg["100"].(string)
			}
			switch failStage.Load().(string) {
			case "add_reject":
				fmt.Fprintf(w, `{"status":400,"msg":"%s %s"}`, secret, token)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"pos":2}}`)
		case "/cart/settle":
			settleCalls.Add(1)
			if fmt.Sprint(b["pos"]) != "[2]" {
				t.Errorf("expected pos array [2], got %v", b["pos"])
			}
			if failStage.Load().(string) == "settle_reject" {
				w.WriteHeader(http.StatusBadGateway)
				fmt.Fprint(w, `<html>bad gateway</html>`)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":88}}`)
		case "/apply_credit":
			payCalls.Add(1)
			if failStage.Load().(string) == "pay_html" {
				fmt.Fprintf(w, `<html>502 %s</html>`, secret)
				return
			}
			fmt.Fprint(w, `{"status":200}`)
		case "/host/list":
			if failStage.Load().(string) == "pay_html" {
				fmt.Fprint(w, `{"status":200,"data":{"list":[]}}`)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"list":[{"invoice_id":88,"id":44,"productid":4,"domainstatus":"Active","nextduedate":2000000000}]}}`)
		case "/host/renew":
			renewCalls.Add(1)
			if b["billingcycles"] != "monthly" {
				t.Errorf("expected billingcycles=monthly, got %v", b)
			}
			if failStage.Load().(string) == "renew_drop" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"invoice_id":89}}`)
		case "/host/details":
			due := "2000000000"
			if failStage.Load().(string) == "renew_advanced" {
				due = "2100000000"
			}
			fmt.Fprintf(w, `{"status":200,"data":{"host_data":{"id":44,"domainstatus":"Active","nextduedate":%q}}}`, due)
		case "/provision/default":
			capturedReinstallOS, _ = b["os"].(string)
			if b["port"] != float64(22) || b["is_api"] != float64(1) || b["func"] != "reinstall" {
				t.Errorf("bad reinstall payload: %v", b)
			}
			if failStage.Load().(string) == "reinstall_fail" {
				fmt.Fprintf(w, `{"status":400,"msg":"%s %s"}`, secret, rootPass)
				return
			}
			fmt.Fprint(w, `{"status":200}`)
		default:
			http.NotFound(w, r)
		}
	})

	// 1. Pre-write checkpoint save failure must stop immediately without sending any write.
	saveErrCtx := mofang.WithCheckpoint(ctx, mofang.Checkpoint{}, func(context.Context, mofang.Checkpoint) error {
		return errors.New("db write failed")
	})
	res, err := a.Provision(saveErrCtx, upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if err != nil || res.Outcome != upstream.OutcomeUnknown || addCalls.Load() != 0 {
		t.Fatalf("save failure must block write: res=%+v err=%v addCalls=%d", res, err, addCalls.Load())
	}

	// 2. First-step explicit rejection returns Rejected, resets checkpoint and does not leak secrets.
	failStage.Store("add_reject")
	var savedCP mofang.Checkpoint
	cpCtx := func() context.Context {
		return mofang.WithCheckpoint(ctx, savedCP, func(_ context.Context, next mofang.Checkpoint) error {
			savedCP = next
			return nil
		})
	}
	res, err = a.Provision(cpCtx(), upstream.ProvisionRequest{
		AccountID: "cp", RemoteSKU: "4", Cycle: "month", CustomerRef: "host-a", Options: map[string]string{"100": "501"},
	})
	if err != nil || res.Outcome != upstream.OutcomeRejected || savedCP.Step != "" {
		t.Fatalf("first-step reject: res=%+v err=%v saved=%+v", res, err, savedCP)
	}
	if capturedHost != "host-a" || capturedSubOpt != "501" {
		t.Fatalf("host/configoption mismatch: host=%q sub=%q", capturedHost, capturedSubOpt)
	}
	raw, _ := json.Marshal([]any{res, savedCP})
	for _, s := range []string{secret, token} {
		if strings.Contains(string(raw), s) {
			t.Fatal("leaked secret in result/checkpoint")
		}
	}

	// 3. Lost settle answer keeps positions and the settling guard; retry never re-adds or re-settles.
	failStage.Store("settle_reject")
	addCalls.Store(0)
	settleCalls.Store(0)
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomeUnknown || savedCP.Step != "settling" || fmt.Sprint(savedCP.Positions) != "[2]" {
		t.Fatalf("uncertain settle lost checkpoint: res=%+v saved=%+v", res, savedCP)
	}
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomeUnknown || addCalls.Load() != 1 || settleCalls.Load() != 1 {
		t.Fatalf("retry replayed add/settle: add=%d settle=%d", addCalls.Load(), settleCalls.Load())
	}

	// 4. Payment HTML error keeps checkpoint "paying"; retry does read-only host lookup and never double-pays.
	savedCP = mofang.Checkpoint{}
	addCalls.Store(0)
	settleCalls.Store(0)
	payCalls.Store(0)
	failStage.Store("pay_html")
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomePending || res.RemoteTaskID != "88" || savedCP.Step != "paying" || savedCP.Order != "88" {
		t.Fatalf("pay html: res=%+v saved=%+v", res, savedCP)
	}
	failStage.Store("")
	res, _ = a.Provision(cpCtx(), upstream.ProvisionRequest{AccountID: "cp", RemoteSKU: "4", Cycle: "month"})
	if res.Outcome != upstream.OutcomeSucceeded || res.RemoteID != "44" || addCalls.Load() != 1 || settleCalls.Load() != 1 || payCalls.Load() != 1 {
		t.Fatalf("resume from paying: res=%+v add=%d settle=%d pay=%d", res, addCalls.Load(), settleCalls.Load(), payCalls.Load())
	}

	// 5. Renew interrupted after POST /host/renew: retry checks details read-only and never re-sends /host/renew.
	savedCP = mofang.Checkpoint{}
	failStage.Store("renew_drop")
	prev := time.Unix(2000000000, 0)
	renewReq := upstream.RenewRequest{Instance: upstream.InstanceRef{AccountID: "cp", RemoteID: "44"}, CycleUnit: "month", PreviousExpiresAt: prev}
	res, _ = a.Renew(cpCtx(), renewReq)
	if res.Outcome != upstream.OutcomeUnknown || savedCP.Step != "renewing" || renewCalls.Load() != 1 {
		t.Fatalf("renew drop: res=%+v saved=%+v calls=%d", res, savedCP, renewCalls.Load())
	}
	failStage.Store("renew_advanced")
	res, _ = a.Renew(cpCtx(), renewReq)
	if res.Outcome != upstream.OutcomeSucceeded || res.ExpiresAt.Unix() != 2100000000 || renewCalls.Load() != 1 {
		t.Fatalf("renew recover: res=%+v calls=%d", res, renewCalls.Load())
	}

	// 6. Reinstall accepts encoded "12|CentOS^CentOS-7.6.1810-x64" and plain "12", and redacts failures.
	failStage.Store("")
	res, err = a.Reinstall(ctx, upstream.ReinstallRequest{
		Instance: upstream.InstanceRef{AccountID: "cp", RemoteID: "44"},
		OSID:     "12|CentOS^CentOS-7.6.1810-x64",
		Password: rootPass,
	})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded || capturedReinstallOS != "12" {
		t.Fatalf("encoded reinstall failed: res=%+v err=%v os=%q", res, err, capturedReinstallOS)
	}
	failStage.Store("reinstall_fail")
	res, err = a.Reinstall(ctx, upstream.ReinstallRequest{
		Instance: upstream.InstanceRef{AccountID: "cp", RemoteID: "44"},
		OSID:     "15",
		Password: rootPass,
	})
	rawReinstall, _ := json.Marshal(res)
	if err != nil || res.Outcome != upstream.OutcomeRejected || strings.Contains(string(rawReinstall), secret) || strings.Contains(string(rawReinstall), rootPass) {
		t.Fatalf("reinstall reject/redaction failed: res=%+v err=%v", res, err)
	}
}
