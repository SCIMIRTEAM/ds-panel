package upstream_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"sync"
	"testing"
	"time"

	"ds-panel/db/migrations"
	"ds-panel/internal/platform"
	"ds-panel/internal/testpg"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
	"ds-panel/internal/upstream/rest"
	"ds-panel/internal/upstream/resttest"
)

type contractHarness struct {
	name      string
	accountID string
	pluginID  string
	adapter   upstream.Adapter

	setSyncMode       func(t *testing.T)
	setAsyncMode      func(t *testing.T)
	advanceAsyncReady func(t *testing.T)
	setQuotaExceeded  func(t *testing.T)
	setDisconnectMode func(t *testing.T)
	setUnknownStatus  func(t *testing.T, on bool)
	setSupportsResume func(t *testing.T, on bool)
	setSupportsLookup func(t *testing.T, on bool)
	instanceCount     func(t *testing.T) int
}

type staticLoader struct {
	mu  sync.Mutex
	acc rest.ResolvedAccount
}

func (l *staticLoader) Load(_ context.Context, accountID string) (rest.ResolvedAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if accountID != l.acc.AccountID {
		return rest.ResolvedAccount{}, upstream.ErrNoAdapter
	}
	cp := l.acc
	cp.Secret = append([]byte(nil), l.acc.Secret...)
	return cp, nil
}

func (l *staticLoader) update(fn func(*rest.Config)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(&l.acc.Config)
}

func randomToken(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func newRESTHarness(t *testing.T) (*contractHarness, *resttest.Server, *staticLoader) {
	t.Helper()
	token := randomToken(t)
	srv := resttest.New("Authorization", "Bearer "+token)
	t.Cleanup(srv.Close)

	cfg := rest.DefaultConfig()
	cfg.TimeoutSeconds = 2
	loader := &staticLoader{
		acc: rest.ResolvedAccount{
			AccountID: "acct-rest-1",
			Endpoint: platform.EndpointPolicy{
				ID: "ep-local", BaseURL: srv.URL(), Status: "enabled", AllowLocal: true,
			},
			Config: cfg,
			Secret: []byte(token),
		},
	}
	adapter := &rest.Adapter{
		Loader: loader,
		Proxy:  &platform.OutboundProxy{Environment: "demo", DefaultTimeout: 2 * time.Second},
	}
	beh := resttest.Behavior{
		Mode: resttest.ModeSync, SupportsLookup: true, SupportsResume: true,
		RetryAfterSeconds: 12, TimeoutDelay: 350 * time.Millisecond, RawUnknownStatus: "migrating_v99",
	}
	apply := func() { srv.SetBehavior(beh) }
	apply()

	h := &contractHarness{
		name:      "generic-rest",
		accountID: "acct-rest-1",
		pluginID:  rest.PluginID,
		adapter:   adapter,
		setSyncMode: func(*testing.T) {
			beh.Mode = resttest.ModeSync
			apply()
		},
		setAsyncMode: func(*testing.T) {
			beh.Mode = resttest.ModeAsync
			beh.AsyncReadyAfter = 1
			apply()
		},
		advanceAsyncReady: func(*testing.T) {
			srv.CompleteAllPending()
		},
		setQuotaExceeded: func(*testing.T) {
			beh.Mode = resttest.ModeQuotaExceeded
			apply()
		},
		setDisconnectMode: func(*testing.T) {
			beh.Mode = resttest.ModeDisconnectAfterCommit
			apply()
		},
		setUnknownStatus: func(_ *testing.T, on bool) {
			beh.UnknownStatus = on
			apply()
		},
		setSupportsResume: func(_ *testing.T, on bool) {
			beh.SupportsResume = on
			loader.update(func(c *rest.Config) { c.SupportsResume = on })
			apply()
		},
		setSupportsLookup: func(_ *testing.T, on bool) {
			beh.SupportsLookup = on
			loader.update(func(c *rest.Config) { c.SupportsLookup = on })
			apply()
		},
		instanceCount: func(*testing.T) int { return srv.InstanceCount() },
	}
	return h, srv, loader
}

func newMockHarness(t *testing.T) *contractHarness {
	t.Helper()
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("mock contract harness requires DS_TEST_PG_DSN")
	}
	pg, err := testpg.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	pg.DB.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"CREATE SCHEMA ds_panel",
		"SET search_path TO ds_panel,pg_catalog",
		migrations.Initial,
		`INSERT INTO installation(site_id,install_id,db_identity,installed_at,environment) VALUES(gen_random_uuid(),gen_random_uuid(),'test',now(),'demo')`,
		`INSERT INTO site_settings(key,value) VALUES('currency','CNY'),('environment','demo')`,
		migrations.Identity,
		migrations.Catalog,
		migrations.Ledger,
		migrations.Upstream,
		migrations.Plugins,
		migrations.Payments,
		migrations.GenericRest,
		migrations.SupportContent,
	} {
		if _, err := pg.DB.Exec(stmt); err != nil {
			t.Fatalf("schema setup failed: %v", err)
		}
	}
	var acctID string
	if err := pg.DB.QueryRow(`INSERT INTO upstream_accounts(name,plugin_id,status) VALUES('Mock Contract','mock','enabled') RETURNING id`).Scan(&acctID); err != nil {
		t.Fatal(err)
	}
	cfg := mock.DefaultConfig()
	saveCfg := func(t *testing.T) {
		t.Helper()
		tx, err := pg.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := mock.EnsureAccount(t.Context(), tx, acctID, &cfg); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	saveCfg(t)

	return &contractHarness{
		name:      "mock",
		accountID: acctID,
		pluginID:  "mock",
		adapter:   mock.Adapter{DB: pg.DB},
		setSyncMode: func(t *testing.T) {
			cfg.Mode = mock.ModeImmediate
			saveCfg(t)
		},
		setAsyncMode: func(t *testing.T) {
			cfg.Mode = mock.ModeDelayed
			cfg.DelaySeconds = 10
			saveCfg(t)
		},
		advanceAsyncReady: func(t *testing.T) {
			tx, _ := pg.DB.Begin()
			if _, err := mock.AdvanceClock(t.Context(), tx, acctID, 30); err != nil {
				t.Fatal(err)
			}
			_ = tx.Commit()
		},
		setQuotaExceeded: func(t *testing.T) {
			cfg.Mode = mock.ModeQuotaExceeded
			saveCfg(t)
		},
		setDisconnectMode: func(t *testing.T) {
			cfg.Mode = mock.ModeDisconnect
			saveCfg(t)
		},
		setUnknownStatus: func(t *testing.T, on bool) {
			cfg.UnknownStatus = on
			saveCfg(t)
		},
		setSupportsResume: func(t *testing.T, on bool) {
			cfg.SupportsResume = on
			saveCfg(t)
		},
		setSupportsLookup: func(t *testing.T, on bool) {
			cfg.SupportsLookup = on
			saveCfg(t)
		},
		instanceCount: func(t *testing.T) int {
			var n int
			if err := pg.DB.QueryRow("SELECT count(*) FROM mock_instances WHERE account_id=$1", acctID).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		},
	}
}

// runSharedAdapterContractSuite verifies identical PLAN.md 7.1/7.2 contract
// behavior across BOTH Mock and Generic REST upstream adapters.
func runSharedAdapterContractSuite(t *testing.T, h *contractHarness) {
	ctx := t.Context()

	// 1. Capabilities check.
	caps, err := h.adapter.Capabilities(ctx, upstream.AccountRef{
		AccountID: h.accountID, PluginID: h.pluginID, Environment: "demo",
	})
	if err != nil {
		t.Fatalf("%s capabilities failed: %v", h.name, err)
	}
	if !caps.SupportsRequired([]string{"month", "quarter", "year"}) || !caps.Idempotent || !caps.AsyncQuery || !caps.Resume {
		t.Fatalf("%s unexpected capabilities: %+v", h.name, caps)
	}

	lister, ok := h.adapter.(upstream.CatalogLister)
	if !ok || !caps.Catalog {
		t.Fatalf("%s missing catalog capability", h.name)
	}
	items, err := lister.ListCatalog(ctx, upstream.AccountRef{AccountID: h.accountID, PluginID: h.pluginID, Environment: "demo"})
	if err != nil || len(items) == 0 || items[0].RemoteSKU == "" || items[0].Costs["month"] == "" || !items[0].Available {
		t.Fatalf("%s invalid catalog: %v", h.name, err)
	}

	// 2. Sync provision + idempotent duplicate replay (10x same key -> exactly 1 instance!).
	h.setSyncMode(t)
	provReq := upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID: "11111111-1111-4111-8111-111111111111", IdempotencyKey: "prov-idem-1",
			ServiceID: "22222222-2222-4222-8222-222222222222", ExpectedVersion: 1,
		},
		AccountID: h.accountID, RemoteSKU: "STD-2C4G", Options: map[string]string{"region": "zone-a"},
		Cycle: "month", CustomerRef: "cust-1",
	}
	var firstRemoteID string
	var firstExp time.Time
	for i := range 10 {
		res, err := h.adapter.Provision(ctx, provReq)
		norm := upstream.NormalizeResult("provision", res, err, nil)
		if norm.Outcome != upstream.OutcomeSucceeded || norm.RemoteID == "" || norm.ExpiresAt == nil {
			t.Fatalf("%s provision attempt %d failed: %+v %v", h.name, i, norm, err)
		}
		if i == 0 {
			firstRemoteID = norm.RemoteID
			firstExp = *norm.ExpiresAt
		} else if norm.RemoteID != firstRemoteID {
			t.Fatalf("%s duplicate provision created distinct instance: %s vs %s", h.name, firstRemoteID, norm.RemoteID)
		}
	}
	if h.instanceCount(t) != 1 {
		t.Fatalf("%s expected exactly 1 instance after 10 idempotent provisions, got %d", h.name, h.instanceCount(t))
	}

	// 3. SyncStatus + Unrecognized raw status -> StatusUnknown.
	snap, err := h.adapter.SyncStatus(ctx, upstream.InstanceRef{AccountID: h.accountID, RemoteID: firstRemoteID})
	if err != nil || !snap.Found || snap.Status != upstream.StatusActive {
		t.Fatalf("%s sync status failed: %+v %v", h.name, snap, err)
	}
	h.setUnknownStatus(t, true)
	unkSnap, err := h.adapter.SyncStatus(ctx, upstream.InstanceRef{AccountID: h.accountID, RemoteID: firstRemoteID})
	if err != nil || !unkSnap.Found || unkSnap.Status != upstream.StatusUnknown || unkSnap.RawStatus == "" {
		t.Fatalf("%s unrecognized status did not map to StatusUnknown: %+v %v", h.name, unkSnap, err)
	}
	h.setUnknownStatus(t, false)

	// 4. Renew + duplicate renew idempotency (extends expiry strictly ONCE).
	renewReq := upstream.RenewRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID: "11111111-1111-4111-8111-111111111112", IdempotencyKey: "renew-idem-1",
			ServiceID: "22222222-2222-4222-8222-222222222222", ExpectedVersion: 2,
		},
		Instance:          upstream.InstanceRef{AccountID: h.accountID, RemoteID: firstRemoteID},
		PreviousExpiresAt: firstExp, CycleUnit: "month", CycleCount: 1,
		TargetPeriodEnd: upstream.AddCycle(firstExp, "month", 1),
	}
	var renewedExp time.Time
	for i := range 3 {
		res, err := h.adapter.Renew(ctx, renewReq)
		norm := upstream.NormalizeResult("renew", res, err, &firstExp)
		if norm.Outcome != upstream.OutcomeSucceeded || norm.ExpiresAt == nil || !norm.ExpiresAt.After(firstExp) {
			t.Fatalf("%s renew attempt %d failed: %+v %v", h.name, i, norm, err)
		}
		if i == 0 {
			renewedExp = *norm.ExpiresAt
		} else if !norm.ExpiresAt.Equal(renewedExp) {
			t.Fatalf("%s duplicate renew extended expiry twice: %v vs %v", h.name, renewedExp, norm.ExpiresAt)
		}
	}

	// 5. Suspend + Unsupported Resume + Supported Resume + Terminate.
	susRes, err := h.adapter.Suspend(ctx, upstream.SuspendRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "11111111-1111-4111-8111-111111111113", IdempotencyKey: "sus-1", ServiceID: "22222222-2222-4222-8222-222222222222", ExpectedVersion: 3},
		Instance:        upstream.InstanceRef{AccountID: h.accountID, RemoteID: firstRemoteID}, ReasonCode: "overdue",
	})
	if norm := upstream.NormalizeResult("suspend", susRes, err, nil); norm.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("%s suspend failed: %+v %v", h.name, norm, err)
	}
	h.setSupportsResume(t, false)
	noRes, err := h.adapter.Resume(ctx, upstream.ResumeRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "11111111-1111-4111-8111-111111111114", IdempotencyKey: "res-unsup", ServiceID: "22222222-2222-4222-8222-222222222222", ExpectedVersion: 4},
		Instance:        upstream.InstanceRef{AccountID: h.accountID, RemoteID: firstRemoteID}, ReasonCode: "payment_received",
	})
	if norm := upstream.NormalizeResult("resume", noRes, err, nil); norm.Outcome != upstream.OutcomeRejected || norm.ErrorCode != upstream.ErrNotSupported {
		t.Fatalf("%s unsupported resume misclassified: %+v %v", h.name, norm, err)
	}
	h.setSupportsResume(t, true)
	resOK, err := h.adapter.Resume(ctx, upstream.ResumeRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "11111111-1111-4111-8111-111111111115", IdempotencyKey: "res-ok", ServiceID: "22222222-2222-4222-8222-222222222222", ExpectedVersion: 4},
		Instance:        upstream.InstanceRef{AccountID: h.accountID, RemoteID: firstRemoteID}, ReasonCode: "payment_received",
	})
	if norm := upstream.NormalizeResult("resume", resOK, err, nil); norm.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("%s resume failed: %+v %v", h.name, norm, err)
	}
	termRes, err := h.adapter.Terminate(ctx, upstream.TerminateRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "11111111-1111-4111-8111-111111111116", IdempotencyKey: "term-1", ServiceID: "22222222-2222-4222-8222-222222222222", ExpectedVersion: 5},
		Instance:        upstream.InstanceRef{AccountID: h.accountID, RemoteID: firstRemoteID},
		IntentID:        "33333333-3333-4333-8333-333333333333", ReasonCode: "admin_terminate",
	})
	if norm := upstream.NormalizeResult("terminate", termRes, err, nil); norm.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("%s terminate failed: %+v %v", h.name, norm, err)
	}

	// 6. Async accepted (202/pending -> remoteTaskId -> LookupOperation -> succeeded).
	h.setAsyncMode(t)
	asyncReq := upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID: "11111111-1111-4111-8111-111111111117", IdempotencyKey: "prov-async-1",
			ServiceID: "22222223-2222-4222-8222-222222222223", ExpectedVersion: 1,
		},
		AccountID: h.accountID, RemoteSKU: "STD-2C4G", Options: map[string]string{}, Cycle: "quarter", CustomerRef: "cust-2",
	}
	pendRes, err := h.adapter.Provision(ctx, asyncReq)
	pendNorm := upstream.NormalizeResult("provision", pendRes, err, nil)
	if pendNorm.Outcome != upstream.OutcomePending || pendNorm.RemoteTaskID == "" {
		t.Fatalf("%s async provision expected pending with remoteTaskId, got %+v %v", h.name, pendNorm, err)
	}
	h.advanceAsyncReady(t)
	lookRes, err := h.adapter.LookupOperation(ctx, upstream.OperationRef{
		AccountID: h.accountID, OperationID: asyncReq.OperationID, IdempotencyKey: asyncReq.IdempotencyKey,
		RemoteTaskID: pendNorm.RemoteTaskID, ServiceID: asyncReq.ServiceID, Action: "provision",
	})
	if norm := upstream.NormalizeResult("provision", lookRes, err, nil); norm.Outcome != upstream.OutcomeSucceeded || norm.RemoteID == "" {
		t.Fatalf("%s async lookup did not converge to succeeded: %+v %v", h.name, norm, err)
	}

	// 7. Quota exceeded -> OutcomeRejected + ErrQuotaExceeded.
	h.setQuotaExceeded(t)
	qRes, err := h.adapter.Provision(ctx, upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID: "11111111-1111-4111-8111-111111111118", IdempotencyKey: "prov-quota-1",
			ServiceID: "22222224-2222-4222-8222-222222222224", ExpectedVersion: 1,
		},
		AccountID: h.accountID, RemoteSKU: "STD-2C4G", Cycle: "month", CustomerRef: "cust-3",
	})
	if norm := upstream.NormalizeResult("provision", qRes, err, nil); norm.Outcome != upstream.OutcomeRejected || norm.ErrorCode != upstream.ErrQuotaExceeded {
		t.Fatalf("%s quota exceeded misclassified: %+v %v", h.name, norm, err)
	}

	// 8. Disconnect after commit -> OutcomeUnknown -> recovered via LookupOperation without duplicate instance!
	h.setDisconnectMode(t)
	beforeCount := h.instanceCount(t)
	discReq := upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID: "11111111-1111-4111-8111-111111111119", IdempotencyKey: "prov-disc-1",
			ServiceID: "22222225-2222-4222-8222-222222222225", ExpectedVersion: 1,
		},
		AccountID: h.accountID, RemoteSKU: "STD-2C4G", Cycle: "month", CustomerRef: "cust-4",
	}
	discRes, err := h.adapter.Provision(ctx, discReq)
	if norm := upstream.NormalizeResult("provision", discRes, err, nil); norm.Outcome != upstream.OutcomeUnknown {
		t.Fatalf("%s disconnect must return unknown, got %+v %v", h.name, norm, err)
	}
	recRes, err := h.adapter.LookupOperation(ctx, upstream.OperationRef{
		AccountID: h.accountID, OperationID: discReq.OperationID, IdempotencyKey: discReq.IdempotencyKey,
		ServiceID: discReq.ServiceID, Action: "provision",
	})
	if norm := upstream.NormalizeResult("provision", recRes, err, nil); norm.Outcome != upstream.OutcomeSucceeded || norm.RemoteID == "" {
		t.Fatalf("%s disconnect recovery lookup failed: %+v %v", h.name, norm, err)
	}
	if h.instanceCount(t) != beforeCount+1 {
		t.Fatalf("%s disconnect recovery created wrong instance count: before=%d after=%d", h.name, beforeCount, h.instanceCount(t))
	}

	// 9. Unsupported lookup -> Capabilities().AsyncQuery==false and LookupOperation returns ErrNotSupported.
	h.setSupportsLookup(t, false)
	capsNoLookup, err := h.adapter.Capabilities(ctx, upstream.AccountRef{AccountID: h.accountID, PluginID: h.pluginID, Environment: "demo"})
	if err != nil || capsNoLookup.AsyncQuery {
		t.Fatalf("%s expected AsyncQuery=false, got %+v %v", h.name, capsNoLookup, err)
	}
	nlRes, err := h.adapter.LookupOperation(ctx, upstream.OperationRef{
		AccountID: h.accountID, IdempotencyKey: discReq.IdempotencyKey, Action: "provision",
	})
	if norm := upstream.NormalizeResult("provision", nlRes, err, nil); norm.Outcome != upstream.OutcomeUnknown || norm.ErrorCode != upstream.ErrNotSupported {
		t.Fatalf("%s unsupported lookup misclassified: %+v %v", h.name, norm, err)
	}
	h.setSupportsLookup(t, true)
}

func TestSharedUpstreamContractSuite_GenericREST(t *testing.T) {
	h, _, _ := newRESTHarness(t)
	runSharedAdapterContractSuite(t, h)
}

func TestSharedUpstreamContractSuite_Mock(t *testing.T) {
	h := newMockHarness(t)
	runSharedAdapterContractSuite(t, h)
}

func TestGenericRESTSpecificFaultsAndWhitelists(t *testing.T) {
	h, srv, loader := newRESTHarness(t)
	ctx := t.Context()

	// 1. Rate limited (HTTP 429 + Retry-After) -> OutcomeUnknown + ErrRateLimited + RetryAfter==12s.
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeRateLimited, RetryAfterSeconds: 12, SupportsLookup: true, SupportsResume: true})
	rlRes, err := h.adapter.Provision(ctx, upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "op-rl", IdempotencyKey: "k-rl", ServiceID: "svc-rl", ExpectedVersion: 1},
		AccountID:       h.accountID, RemoteSKU: "STD", Cycle: "month",
	})
	if err != nil || rlRes.Outcome != upstream.OutcomeUnknown || rlRes.ErrorCode != upstream.ErrRateLimited || rlRes.RetryAfter != 12*time.Second {
		t.Fatalf("rate limit response mishandled: %+v %v", rlRes, err)
	}

	// 2. HTTP 200 missing remoteId -> MUST NOT succeed; must downgrade to OutcomeUnknown + ErrInvalidEvidence!
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeMissingRemoteID, SupportsLookup: true, SupportsResume: true})
	missRes, err := h.adapter.Provision(ctx, upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "op-miss", IdempotencyKey: "k-miss", ServiceID: "svc-miss", ExpectedVersion: 1},
		AccountID:       h.accountID, RemoteSKU: "STD", Cycle: "month",
	})
	if err != nil || missRes.Outcome != upstream.OutcomeUnknown || missRes.ErrorCode != upstream.ErrInvalidEvidence {
		t.Fatalf("missing remoteId on 200 not downgraded to unknown/invalid_evidence: %+v %v", missRes, err)
	}

	// 3. Invalid JSON response -> OutcomeUnknown + ErrInvalidEvidence!
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeInvalidJSON, SupportsLookup: true, SupportsResume: true})
	badJSON, err := h.adapter.Provision(ctx, upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "op-json", IdempotencyKey: "k-json", ServiceID: "svc-json", ExpectedVersion: 1},
		AccountID:       h.accountID, RemoteSKU: "STD", Cycle: "month",
	})
	if err != nil || badJSON.Outcome != upstream.OutcomeUnknown || badJSON.ErrorCode != upstream.ErrInvalidEvidence {
		t.Fatalf("invalid JSON not mapped to unknown/invalid_evidence: %+v %v", badJSON, err)
	}

	// 4. Timeout -> OutcomeUnknown + ErrUnavailable (NEVER OutcomeRejected!).
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeTimeout, TimeoutDelay: 400 * time.Millisecond, SupportsLookup: true, SupportsResume: true})
	shortCtx, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	defer cancel()
	toRes, err := h.adapter.Provision(shortCtx, upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "op-to", IdempotencyKey: "k-to", ServiceID: "svc-to", ExpectedVersion: 1},
		AccountID:       h.accountID, RemoteSKU: "STD", Cycle: "month",
	})
	if err != nil || toRes.Outcome != upstream.OutcomeUnknown || toRes.ErrorCode != upstream.ErrUnavailable {
		t.Fatalf("timeout not mapped to unknown/unavailable: %+v %v", toRes, err)
	}

	// 5. Server returns 501 on LookupOperation even if config thought lookup was supported -> ErrNotSupported!
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeSync, SupportsLookup: false, SupportsResume: true})
	nl501, err := h.adapter.LookupOperation(ctx, upstream.OperationRef{
		AccountID: h.accountID, IdempotencyKey: "any-key", Action: "provision",
	})
	if err != nil || nl501.Outcome != upstream.OutcomeUnknown || nl501.ErrorCode != upstream.ErrNotSupported {
		t.Fatalf("HTTP 501 lookup not mapped to unknown/not_supported: %+v %v", nl501, err)
	}

	// 6. Strict whitelist mapping: AllowedOptionFields strips unlisted keys, CycleMap maps cycle, fixed RegionMode injects regionCode.
	srv.SetBehavior(resttest.Behavior{Mode: resttest.ModeSync, SupportsLookup: true, SupportsResume: true})
	loader.update(func(c *rest.Config) {
		c.AllowedOptionFields = []string{"cpu", "os"}
		c.RegionMode = "fixed"
		c.RegionCode = "ap-east-1"
		c.CycleMap = map[string]string{"month": "monthly", "quarter": "quarterly", "year": "annual"}
	})
	wlRes, err := h.adapter.Provision(ctx, upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{OperationID: "op-wl", IdempotencyKey: "k-wl", ServiceID: "svc-wl", ExpectedVersion: 1},
		AccountID:       h.accountID, RemoteSKU: "STD", Cycle: "month",
		Options: map[string]string{"cpu": "2", "os": "debian12", "injected_script": "$(rm -rf /)"},
	})
	if err != nil || wlRes.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("whitelist provision failed: %+v %v", wlRes, err)
	}
	sent := srv.LastProvisionBody()
	if sent["cycle"] != "monthly" {
		t.Fatalf("expected mapped cycle 'monthly', got %v", sent["cycle"])
	}
	opts, _ := sent["options"].(map[string]any)
	if opts["cpu"] != "2" || opts["region"] != "ap-east-1" || opts["injected_script"] != nil {
		t.Fatalf("whitelist option filtering failed: %+v", opts)
	}
}
