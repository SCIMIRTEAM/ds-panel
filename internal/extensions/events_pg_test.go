package extensions_test

import (
	"database/sql"
	"encoding/base64"
	"os"
	"testing"
	"time"

	"ds-panel/db/migrations"
	"ds-panel/extensions/samples"
	"ds-panel/internal/extensions"
	"ds-panel/internal/install"
	"ds-panel/internal/testpg"
)

func setupPluginPG(t *testing.T) (*sql.DB, *extensions.Host, string) {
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
		migrations.ThemesMarket,
	} {
		if _, err := pg.DB.Exec(stmt); err != nil {
			t.Fatalf("schema setup failed: %v", err)
		}
	}
	var actorID string
	if err := pg.DB.QueryRow(`INSERT INTO users(email_norm,password_hash) VALUES('owner@example.invalid','hash') RETURNING id`).Scan(&actorID); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	sb := extensions.NewSandbox(extensions.DefaultSandboxLimits())
	t.Cleanup(func() { sb.Close(t.Context()) })
	h := &extensions.Host{
		DB: pg.DB, Vault: install.Vault{}, Sandbox: sb,
		SiteID: "11111111-1111-4111-8111-111111111111", DataDir: dataDir, Environment: "demo",
	}
	return pg.DB, h, actorID
}

func TestAsyncEventOrderingBackoffIsolationReplayAndHookTimeout(t *testing.T) {
	db, host, actorID := setupPluginPG(t)
	ctx := t.Context()

	// Register TEST-ONLY key & endpoint, import and enable SampleV1.
	tx, _ := db.Begin()
	if _, err := host.AddTrustKey(ctx, tx, actorID, extensions.TrustKeyInput{
		KeyID: samples.TestOnlyKeyID, Publisher: samples.TestOnlyPublisher,
		PublicKey: samples.TestOnlyPublicKeyBase64(), IsTestKey: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := host.SaveEndpoint(ctx, tx, actorID, extensions.EndpointInput{
		ID: "ep-1", Name: "EP", BaseURL: "https://api.example.invalid", Status: "enabled",
	}); err != nil {
		t.Fatal(err)
	}
	v1 := samples.SampleV1()
	if _, _, err := host.ImportPackage(ctx, tx, actorID, extensions.ImportInput{
		PackageBase64: encodeB64(v1.ZipBytes), Envelope: &v1.Envelope,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := host.SetGrants(ctx, tx, actorID, extensions.GrantInput{
		PluginID: "org.dspanel.sample", Version: "1.0.0", Scope: "site",
		Capabilities: []string{"settings.read", "kv.own", "events.subscribe"},
	}); err != nil {
		t.Fatal(err)
	}
	// Insert settings revision directly without secret (or configure minimal valid values)
	if _, err := tx.ExecContext(ctx, `INSERT INTO plugin_settings(plugin_id,scope,schema_version,revision,values,secret_refs)
 VALUES('org.dspanel.sample','site',1,1,'{"endpointId":"ep-1","regionMode":"mapped","timeoutSeconds":8,"syncMinutes":15}'::jsonb,'{"credentialRef":{"secretId":"s1","rotatedAt":"2026-01-01T00:00:00Z"}}'::jsonb)`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := host.Enable(ctx, actorID, "org.dspanel.sample", "1.0.0"); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	// 1. Emit two ordered events on the same aggregate: seq=1 fails (FORCE_EVENT_FAIL), seq=2 succeeds.
	aggID := "22222222-2222-4222-8222-222222222222"
	tx, _ = db.Begin()
	ev1, err := extensions.EmitEvent(ctx, tx, "order.paid", aggID, 1, "", map[string]any{"tag": "FORCE_EVENT_FAIL"})
	if err != nil {
		t.Fatal(err)
	}
	ev2, err := extensions.EmitEvent(ctx, tx, "order.paid", aggID, 2, "", map[string]any{"tag": "OK"})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Run 5 retry failures verifying backoff schedule (10s, 1m, 5m, 30m, 2h) and verifying seq=2 NEVER runs ahead of seq=1!
	for i, expectedDelay := range extensions.EventBackoffSteps {
		before := time.Now().UTC()
		worked, err := host.ProcessOneEvent(ctx)
		if err != nil || !worked {
			t.Fatalf("attempt %d failed: %v %v", i+1, worked, err)
		}
		var state1, state2 string
		var nextRun time.Time
		if db.QueryRow("SELECT state,next_run_at FROM plugin_event_deliveries WHERE event_id=$1", ev1).Scan(&state1, &nextRun) != nil {
			t.Fatal("missing ev1 delivery")
		}
		if db.QueryRow("SELECT state FROM plugin_event_deliveries WHERE event_id=$1", ev2).Scan(&state2) != nil {
			t.Fatal("missing ev2 delivery")
		}
		if state1 != "queued" || state2 != "queued" {
			t.Fatalf("attempt %d ordering violated: ev1=%s ev2=%s", i+1, state1, state2)
		}
		actualDelay := nextRun.Sub(before)
		if actualDelay < expectedDelay-2*time.Second || actualDelay > expectedDelay+5*time.Second {
			t.Fatalf("attempt %d wrong backoff: got %v, want ~%v", i+1, actualDelay, expectedDelay)
		}
		// Advance next_run_at so next retry runs immediately.
		if _, err := db.Exec("UPDATE plugin_event_deliveries SET next_run_at=now() WHERE event_id=$1", ev1); err != nil {
			t.Fatal(err)
		}
	}

	// 6th attempt exhausts retries and isolates ev1; ev2 MUST remain blocked behind isolated ev1!
	if worked, err := host.ProcessOneEvent(ctx); err != nil || !worked {
		t.Fatalf("6th attempt failed: %v %v", worked, err)
	}
	var st1, st2 string
	_ = db.QueryRow("SELECT state FROM plugin_event_deliveries WHERE event_id=$1", ev1).Scan(&st1)
	_ = db.QueryRow("SELECT state FROM plugin_event_deliveries WHERE event_id=$1", ev2).Scan(&st2)
	if st1 != "isolated" || st2 != "queued" {
		t.Fatalf("expected ev1=isolated, ev2=queued; got %s / %s", st1, st2)
	}
	// Verify ProcessOneEvent refuses to skip isolated ev1 to run ev2!
	if worked, err := host.ProcessOneEvent(ctx); err != nil || worked {
		t.Fatalf("out-of-order delivery bypassed isolated predecessor: worked=%v err=%v", worked, err)
	}

	// Fix event payload (simulating issue resolved), replay ev1 preserving EXACT eventId -> both ev1 & ev2 complete in order and write KV!
	if _, err := db.Exec(`UPDATE plugin_events SET data='{"tag":"FIXED"}'::jsonb WHERE event_id=$1`, ev1); err != nil {
		t.Fatal(err)
	}
	tx, _ = db.Begin()
	if err := host.ReplayDelivery(ctx, tx, ev1, "org.dspanel.sample"); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	if err := host.DrainEvents(ctx); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow("SELECT state FROM plugin_event_deliveries WHERE event_id=$1", ev1).Scan(&st1)
	_ = db.QueryRow("SELECT state FROM plugin_event_deliveries WHERE event_id=$1", ev2).Scan(&st2)
	if st1 != "done" || st2 != "done" {
		t.Fatalf("expected both deliveries done after replay: ev1=%s ev2=%s", st1, st2)
	}
	var kvVal []byte
	if err := db.QueryRow("SELECT value FROM plugin_kv WHERE plugin_id='org.dspanel.sample' AND key='last_order_event'").Scan(&kvVal); err != nil || string(kvVal) != "processed" {
		t.Fatalf("event handler KV write missing: %q %v", kvVal, err)
	}

	// 2. Test hook timeout (100ms): blocking hook rejects, display hook degrades cleanly!
	loop := samples.SampleFault("org.dspanel.loop", "循环超时插件", "loop", []string{}, []extensions.ManifestHook{
		{Name: "order.beforeCreate", Handler: "hang", Priority: 1},
		{Name: "catalog.decorate", Handler: "hang", Priority: 1},
	})
	tx, _ = db.Begin()
	if _, _, err := host.ImportPackage(ctx, tx, actorID, extensions.ImportInput{
		PackageBase64: encodeB64(loop.ZipBytes), Envelope: &loop.Envelope,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE plugins SET state='enabled',active_version='1.0.0' WHERE plugin_id='org.dspanel.loop'`); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()

	start := time.Now()
	if _, err := host.RunValidationHook(ctx, "order.beforeCreate", map[string]any{"sku": "OK"}); err == nil {
		t.Fatal("infinite-loop blocking hook did not reject operation")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("blocking hook timeout took too long: %v", elapsed)
	}
	// Display hook degrades cleanly and still returns tags from healthy SampleV1!
	tags := host.RunDecorationHook(ctx, "catalog.decorate", map[string]any{"surface": "shop"})
	if len(tags) == 0 || tags[0].Label != "官方验证" {
		t.Fatalf("display hook did not degrade cleanly around timeout plugin: %+v", tags)
	}
}

func encodeB64(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}
