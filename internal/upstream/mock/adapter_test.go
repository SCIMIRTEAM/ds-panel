package mock_test

import (
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"ds-panel/db/migrations"
	"ds-panel/internal/testpg"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
)

func setupMockDB(t *testing.T, env string) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("DS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("requires DS_TEST_PG_DSN")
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
		`INSERT INTO installation(site_id,install_id,db_identity,installed_at,environment) VALUES(gen_random_uuid(),gen_random_uuid(),'test',now(),'` + env + `')`,
		`INSERT INTO site_settings(key,value) VALUES('currency','CNY'),('environment','` + env + `')`,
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
			t.Fatalf("migration setup failed: %v", err)
		}
	}
	if env != "demo" {
		return pg.DB, ""
	}
	var accountID string
	if err := pg.DB.QueryRow(`INSERT INTO upstream_accounts(name,plugin_id,status) VALUES('demo-mock','mock','enabled') RETURNING id`).Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	return pg.DB, accountID
}

func TestMockProductionBlockedInDBAndAdapter(t *testing.T) {
	db, _ := setupMockDB(t, "production")
	if _, err := db.Exec(`INSERT INTO upstream_accounts(name,plugin_id,status) VALUES('forbidden','mock','enabled')`); err == nil {
		t.Fatal("production DB allowed mock upstream_account")
	}
	var placeholderID string
	if err := db.QueryRow(`INSERT INTO upstream_accounts(name,plugin_id,status) VALUES('ok','placeholder','enabled') RETURNING id`).Scan(&placeholderID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO mock_accounts(account_id) VALUES($1)`, placeholderID); err == nil {
		t.Fatal("production DB allowed mock_accounts row")
	}
	a := mock.Adapter{DB: db}
	if _, err := a.Capabilities(t.Context(), upstream.AccountRef{AccountID: placeholderID, Environment: "production"}); !errors.Is(err, upstream.ErrForbiddenMock) {
		t.Fatalf("expected ErrForbiddenMock, got %v", err)
	}
}

func TestMockIdempotencyClockDisconnectDelayedAndOutOfOrder(t *testing.T) {
	db, accountID := setupMockDB(t, "demo")
	ctx := t.Context()
	a := mock.Adapter{DB: db}

	// 1. Submitting the same Provision 10 times produces exactly one instance.
	svcID := "11111111-1111-4111-8111-111111111111"
	opID := "22222222-2222-4222-8222-222222222222"
	req := upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID:     opID,
			IdempotencyKey:  "provision:order-1",
			ServiceID:       svcID,
			ExpectedVersion: 1,
		},
		AccountID:   accountID,
		RemoteSKU:   "COMPUTE-S",
		Options:     map[string]string{"region": "ap-1"},
		Cycle:       "month",
		CustomerRef: "SV1",
	}
	var firstRemote string
	var firstExpiry time.Time
	for i := range 10 {
		res, err := a.Provision(ctx, req)
		if err != nil || res.Outcome != upstream.OutcomeSucceeded {
			t.Fatalf("attempt %d failed: %+v %v", i, res, err)
		}
		if i == 0 {
			firstRemote = res.RemoteID
			firstExpiry = *res.ExpiresAt
		} else if res.RemoteID != firstRemote || !res.ExpiresAt.Equal(firstExpiry) {
			t.Fatalf("divergent replay on attempt %d", i)
		}
	}
	var count int
	if db.QueryRow("SELECT count(*) FROM mock_instances WHERE account_id=$1", accountID).Scan(&count) != nil || count != 1 {
		t.Fatalf("expected 1 mock instance, got %d", count)
	}

	// 2. Advance virtual clock and renew 5 times with same key -> extends once.
	tx, _ := db.Begin()
	if _, err := mock.AdvanceClock(ctx, tx, accountID, 10*86400); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	renewReq := upstream.RenewRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID:     "33333333-3333-4333-8333-333333333333",
			IdempotencyKey:  "renew:order-2",
			ServiceID:       svcID,
			ExpectedVersion: 2,
		},
		Instance:          upstream.InstanceRef{AccountID: accountID, RemoteID: firstRemote},
		PreviousExpiresAt: firstExpiry,
		CycleUnit:         "month",
		CycleCount:        1,
	}
	expectedRenewed := upstream.AddCycle(firstExpiry, "month", 1)
	for range 5 {
		res, err := a.Renew(ctx, renewReq)
		if err != nil || res.Outcome != upstream.OutcomeSucceeded || !res.ExpiresAt.Equal(expectedRenewed) {
			t.Fatalf("renew replay extended multiple times or failed: %+v %v", res, err)
		}
	}

	// 3. Delayed mode persists across new Adapter instances (simulated restart).
	tx, _ = db.Begin()
	cfg := mock.DefaultConfig()
	cfg.Mode = mock.ModeDelayed
	cfg.DelaySeconds = 60
	if err := mock.EnsureAccount(ctx, tx, accountID, &cfg); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	delayedReq := upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID:     "44444444-4444-4444-8444-444444444444",
			IdempotencyKey:  "provision:order-delayed",
			ServiceID:       "55555555-5555-4555-8555-555555555555",
			ExpectedVersion: 1,
		},
		AccountID: accountID,
		RemoteSKU: "COMPUTE-S",
		Cycle:     "month",
	}
	res, err := a.Provision(ctx, delayedReq)
	if err != nil || res.Outcome != upstream.OutcomePending || res.RemoteTaskID == "" {
		t.Fatalf("expected pending delayed provision, got %+v %v", res, err)
	}
	restarted := mock.Adapter{DB: db}
	lookupRef := upstream.OperationRef{AccountID: accountID, IdempotencyKey: delayedReq.IdempotencyKey, RemoteTaskID: res.RemoteTaskID, Action: "provision"}
	if still, err := restarted.LookupOperation(ctx, lookupRef); err != nil || still.Outcome != upstream.OutcomePending {
		t.Fatalf("expected still pending before clock advance, got %+v %v", still, err)
	}
	tx, _ = db.Begin()
	_, _ = mock.AdvanceClock(ctx, tx, accountID, 61)
	_ = tx.Commit()
	done, err := restarted.LookupOperation(ctx, lookupRef)
	if err != nil || done.Outcome != upstream.OutcomeSucceeded || done.RemoteID == "" {
		t.Fatalf("delayed op did not complete after restart + clock advance: %+v %v", done, err)
	}

	// 4. Disconnect mode commits durably and LookupOperation recovers cleanly.
	tx, _ = db.Begin()
	cfg.Mode = mock.ModeDisconnect
	_ = mock.EnsureAccount(ctx, tx, accountID, &cfg)
	_ = tx.Commit()
	discReq := upstream.ProvisionRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID:     "66666666-6666-4666-8666-666666666666",
			IdempotencyKey:  "provision:order-disconnect",
			ServiceID:       "77777777-7777-4777-8777-777777777777",
			ExpectedVersion: 1,
		},
		AccountID: accountID,
		RemoteSKU: "COMPUTE-S",
		Cycle:     "month",
	}
	lost, err := a.Provision(ctx, discReq)
	if err != nil || lost.Outcome != upstream.OutcomeUnknown {
		t.Fatalf("expected unknown on disconnect, got %+v %v", lost, err)
	}
	recovered, err := restarted.LookupOperation(ctx, upstream.OperationRef{AccountID: accountID, IdempotencyKey: discReq.IdempotencyKey, Action: "provision"})
	if err != nil || recovered.Outcome != upstream.OutcomeSucceeded || recovered.RemoteID == "" {
		t.Fatalf("disconnect lookup recovery failed: %+v %v", recovered, err)
	}

	// 5. Out-of-order sync emits stale pre-termination snapshot once after terminate.
	tx, _ = db.Begin()
	cfg.Mode = mock.ModeOutOfOrder
	_ = mock.EnsureAccount(ctx, tx, accountID, &cfg)
	_ = tx.Commit()
	termRes, err := a.Terminate(ctx, upstream.TerminateRequest{
		OperationHeader: upstream.OperationHeader{
			OperationID:     "88888888-8888-4888-8888-888888888888",
			IdempotencyKey:  "terminate:svc-1",
			ServiceID:       svcID,
			ExpectedVersion: 3,
		},
		Instance:   upstream.InstanceRef{AccountID: accountID, RemoteID: firstRemote},
		IntentID:   "99999999-9999-4999-8999-999999999999",
		ReasonCode: "admin_terminate",
	})
	if err != nil || termRes.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("terminate failed: %+v %v", termRes, err)
	}
	staleSnap, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: accountID, RemoteID: firstRemote})
	if err != nil || !staleSnap.Found || staleSnap.Status != upstream.StatusActive || staleSnap.Revision >= termRes.Revision {
		t.Fatalf("expected stale active snapshot with older revision, got %+v %v", staleSnap, err)
	}
	freshSnap, err := a.SyncStatus(ctx, upstream.InstanceRef{AccountID: accountID, RemoteID: firstRemote})
	if err != nil || !freshSnap.Found || freshSnap.Status != upstream.StatusTerminated {
		t.Fatalf("expected terminated snapshot after stale consumed, got %+v %v", freshSnap, err)
	}
}
