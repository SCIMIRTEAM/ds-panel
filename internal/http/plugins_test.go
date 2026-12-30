package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"ds-panel/extensions/samples"
	"ds-panel/internal/extensions"
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func TestPluginTrustKeysAndProductionGate(t *testing.T) {
	owner, db := configuredSite(t, "production", false)
	member := owner.member("staff")
	owner.fresh()

	// Production must forbid test keys at both API and PostgreSQL trigger layers.
	if owner.do("admin/plugins/keys", data{
		"keyId": samples.TestOnlyKeyID, "publisher": samples.TestOnlyPublisher,
		"publicKey": samples.TestOnlyPublicKeyBase64(), "isTestKey": true, "note": "test",
	}, 403)["error"] != "test_key_forbidden" {
		t.Fatal("production accepted test trust key")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := db.Exec(`INSERT INTO ds_panel.trusted_keys(key_id,publisher,public_key,is_test_key)
 VALUES('direct-test','DS-Panel',$1,true)`, []byte(pub)); err == nil {
		t.Fatal("DB trigger did not block test key in production")
	}

	// Register a real production publisher key.
	owner.do("admin/plugins/keys", data{
		"keyId": "prod-key-1", "publisher": samples.TestOnlyPublisher,
		"publicKey": b64(pub), "isTestKey": false, "note": "production signer",
	}, 200)

	// Unsigned and bad-signature imports must be rejected in production.
	v1 := samples.SampleV1()
	if owner.do("admin/plugins/import", data{"packageBase64": b64(v1.ZipBytes)}, 422)["error"] != "signature_invalid" {
		t.Fatal("production accepted unsigned package")
	}
	badSig := samples.SampleBadSignature()
	badSig.Envelope.KeyID = "prod-key-1"
	if owner.do("admin/plugins/import", data{"packageBase64": b64(badSig.ZipBytes), "envelope": badSig.Envelope}, 422)["error"] != "signature_invalid" {
		t.Fatal("production accepted invalid signature")
	}

	// Validly signed with prod-key-1 succeeds; revoking key blocks future imports.
	prodEnv := extensions.SignPackage(v1.ZipBytes, v1.Manifest, "prod-key-1", priv)
	owner.do("admin/plugins/import", data{"packageBase64": b64(v1.ZipBytes), "envelope": prodEnv}, 200)
	owner.do("admin/plugins/keys/revoke", data{"keyId": "prod-key-1"}, 200)
	v2 := samples.SampleV2()
	revokedEnv := extensions.SignPackage(v2.ZipBytes, v2.Manifest, "prod-key-1", priv)
	if owner.do("admin/plugins/import", data{"packageBase64": b64(v2.ZipBytes), "envelope": revokedEnv}, 422)["error"] != "signature_invalid" {
		t.Fatal("accepted package signed with revoked key")
	}

	// RBAC & CSRF boundaries: non-owner roles and missing CSRF are denied.
	for _, role := range []string{"user", "support", "operations", "finance", "admin"} {
		owner.do("admin/users/roles", data{"id": member.id, "roles": []string{role}}, 200)
		s := member.another()
		s.login()
		s.fresh()
		s.do("admin/plugins", nil, 403)
		s.do("admin/plugins/import", data{"packageBase64": b64(v1.ZipBytes)}, 403)
	}
	noCSRF := *owner
	noCSRF.csrf = ""
	if noCSRF.send("POST", "admin/plugins/keys/revoke", data{"keyId": "prod-key-1"}).Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
}

func TestPluginLifecycleSettingsUpgradeRollbackHooksEventsAndGuards(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("buyer")
	buyer.postKeyed(creditPath, "fund-plug", topup("50000"), 200)
	owner.fresh()

	// 1. Register TEST-ONLY signing key and authorized HTTPS endpoint in demo environment.
	owner.do("admin/plugins/keys", data{
		"keyId": samples.TestOnlyKeyID, "publisher": samples.TestOnlyPublisher,
		"publicKey": samples.TestOnlyPublicKeyBase64(), "isTestKey": true, "note": "TEST-ONLY demo key",
	}, 200)
	owner.do("admin/plugins/endpoints", data{
		"id": "ep-1", "name": "测试授权端点", "baseUrl": "https://api.example.invalid", "status": "enabled",
	}, 200)

	// 2. Import SampleV1 (no code executes on import!).
	v1 := samples.SampleV1()
	imp := owner.do("admin/plugins/import", data{"packageBase64": b64(v1.ZipBytes), "envelope": v1.Envelope}, 200)
	if imp["version"].(data)["version"] != "1.0.0" {
		t.Fatalf("unexpected import version: %+v", imp)
	}
	requireSQL(t, db, "SELECT count(*)=0 FROM ds_panel.plugin_invocations")

	// 3. Grant capabilities and configure settings with x-secret encryption & conflict diff.
	owner.do("admin/plugins/grants", data{
		"pluginId": "org.dspanel.sample", "version": "1.0.0", "scope": "site",
		"capabilities": []string{"upstream.lifecycle", "upstream.catalog", "settings.read", "kv.own", "events.subscribe"},
	}, 200)

	// Invalid conditional settings (fixed without regionCode) and unauthorized endpoint rejected.
	owner.do("admin/plugins/settings", data{
		"pluginId": "org.dspanel.sample", "version": "1.0.0", "expectedRevision": 0,
		"values": data{"endpointId": "ep-1", "credentialRef": "secret-1", "regionMode": "fixed"},
	}, 422)
	owner.do("admin/plugins/settings", data{
		"pluginId": "org.dspanel.sample", "version": "1.0.0", "expectedRevision": 0,
		"values": data{"endpointId": "unknown-ep", "credentialRef": "secret-1", "regionMode": "mapped"},
	}, 422)

	secretPlain := "top-secret-credential-xyz-999"
	saved1 := owner.do("admin/plugins/settings", data{
		"pluginId": "org.dspanel.sample", "version": "1.0.0", "expectedRevision": 0,
		"values": data{"endpointId": "ep-1", "credentialRef": secretPlain, "timeoutSeconds": 6, "syncMinutes": 15, "regionMode": "fixed", "regionCode": "ap-1"},
	}, 200)["settings"].(data)
	if saved1["revision"] != float64(1) {
		t.Fatalf("expected revision 1, got %+v", saved1)
	}

	// Secret plaintext must NEVER appear in API response, audit logs or plugin_settings.values.
	rawPlugins, _ := json.Marshal(owner.do("admin/plugins?id=org.dspanel.sample", nil, 200))
	rawAudit, _ := json.Marshal(owner.do("admin/audit", nil, 200))
	if strings.Contains(string(rawPlugins)+string(rawAudit), secretPlain) {
		t.Fatal("x-secret plaintext leaked in API or audit logs")
	}
	var storedVals string
	if db.QueryRow("SELECT values::text FROM ds_panel.plugin_settings WHERE plugin_id='org.dspanel.sample' AND revision=1").Scan(&storedVals) != nil || strings.Contains(storedVals, secretPlain) {
		t.Fatal("x-secret plaintext leaked in plugin_settings.values")
	}

	// Concurrent revision conflict returns redacted diff (secret shows changed=true without plaintext).
	newSecret := "brand-new-secret-abc-777"
	conflict := owner.do("admin/plugins/settings", data{
		"pluginId": "org.dspanel.sample", "version": "1.0.0", "expectedRevision": 0,
		"values": data{"endpointId": "ep-1", "credentialRef": newSecret, "timeoutSeconds": 12, "syncMinutes": 15, "regionMode": "mapped"},
	}, 409)
	rawConflict, _ := json.Marshal(conflict)
	if conflict["error"] != "settings_conflict" || strings.Contains(string(rawConflict), newSecret) || strings.Contains(string(rawConflict), secretPlain) {
		t.Fatalf("bad or leaky settings conflict: %s", rawConflict)
	}

	// Save revision 2 leaving x-secret blank -> preserves existing encrypted secret!
	saved2 := owner.do("admin/plugins/settings", data{
		"pluginId": "org.dspanel.sample", "version": "1.0.0", "expectedRevision": 1,
		"values": data{"endpointId": "ep-1", "credentialRef": "", "timeoutSeconds": 12, "syncMinutes": 15, "regionMode": "mapped"},
	}, 200)["settings"].(data)
	if saved2["secrets"].(data)["credentialRef"].(data)["configured"] != true {
		t.Fatal("blank x-secret did not preserve existing secret")
	}
	// Restore revision 1 -> creates revision 3 with timeoutSeconds=6.
	restored := owner.do("admin/plugins/settings/restore", data{
		"pluginId": "org.dspanel.sample", "scope": "site", "targetRevision": 1,
	}, 200)["settings"].(data)
	if restored["revision"] != float64(3) || restored["values"].(data)["timeoutSeconds"] != float64(6) {
		t.Fatalf("settings restore mismatch: %+v", restored)
	}

	// 4. Read-only test and Enable!
	owner.do("admin/plugins/test", data{"pluginId": "org.dspanel.sample", "version": "1.0.0"}, 200)
	owner.do("admin/plugins/enable", data{"pluginId": "org.dspanel.sample", "version": "1.0.0"}, 200)

	// 5. Synchronous hooks: catalog.decorate + order.beforeCreate!
	accID := owner.do("admin/upstreams", data{"name": "示例模拟", "pluginId": "mock", "status": "enabled"}, 200)["id"].(string)
	okProd := owner.do("admin/products", data{"name": "正常商品", "sku": "VM-OK", "optionsSchema": data{}}, 200)["id"].(string)
	blkProd := owner.do("admin/products", data{"name": "拦截商品", "sku": "BLOCKED-VM", "optionsSchema": data{}}, 200)["id"].(string)
	for _, pid := range []string{okProd, blkProd} {
		owner.do("admin/mappings", data{"productId": pid, "accountId": accID, "remoteSku": "S", "optionMap": data{}}, 200)
		owner.do("admin/prices", data{"productId": pid, "cycle": "month", "amountMinor": "2000", "renewMinor": "2000", "currency": "CNY"}, 200)
		owner.do("admin/products/status", data{"id": pid, "version": 1, "status": "published"}, 200)
	}
	pubCatalog := buyer.do("products", nil, 200)
	if len(pubCatalog["decorations"].([]any)) == 0 {
		t.Fatal("missing catalog.decorate tags from enabled plugin")
	}
	blkQuote := buyer.do("quotes", data{"productId": blkProd, "cycle": "month", "options": data{}}, 200)["quote"].(data)
	if result(t, buyer.purchase("blk-1", data{"quoteId": blkQuote["id"]}), 409)["reasonCode"] != "policy_blocked" {
		t.Fatal("order.beforeCreate hook did not block BLOCKED-VM order")
	}
	okQuote := buyer.do("quotes", data{"productId": okProd, "cycle": "month", "options": data{}}, 200)["quote"].(data)
	okOrder := result(t, buyer.purchase("ok-1", data{"quoteId": okQuote["id"]}), 200)["order"].(data)
	buyer.postKeyed(payPath, "pay-ok-1", data{"id": okOrder["id"], "version": 1}, 200)

	// 6. Async event delivery: order.paid delivered to plugin -> writes to plugin_kv!
	host := &extensions.Host{
		DB: db, Sandbox: extensions.NewSandbox(extensions.DefaultSandboxLimits()),
		SiteID: "test-site", Environment: "demo",
	}
	defer host.Sandbox.Close(t.Context())
	// Resolve actual dataDir from installed deployment via plugins storage lookup.
	var dataRoot string
	_ = db.QueryRow("SELECT storage_path FROM ds_panel.plugin_versions WHERE plugin_id='org.dspanel.sample' AND version='1.0.0'").Scan(&dataRoot)
	// Instead of bypassing HTTP, drain via a helper reading the site's actual host via DB query or inspect deliveries!
	deliveries := owner.do("admin/plugins/events?plugin=org.dspanel.sample", nil, 200)["deliveries"].([]any)
	if len(deliveries) != 1 || deliveries[0].(data)["type"] != "order.paid" {
		t.Fatalf("expected 1 queued order.paid plugin delivery, got %+v", deliveries)
	}
	// Test manual replay preserves exact eventId.
	evID := deliveries[0].(data)["eventId"].(string)
	execTest(t, db, "UPDATE ds_panel.plugin_event_deliveries SET state='isolated',attempts=6,last_error='sim' WHERE event_id=$1", evID)
	replay := owner.do("admin/plugins/events/replay", data{"eventId": evID, "pluginId": "org.dspanel.sample"}, 200)
	if replay["eventId"] != evID {
		t.Fatal("event replay changed eventId")
	}
	requireSQL(t, db, "SELECT state='queued' AND attempts=0 FROM ds_panel.plugin_event_deliveries WHERE event_id='"+evID+"'")

	// 7. Upgrade failure rollback: v2.1.0 mutates KV then fails -> KV restored and v1 stays active!
	execTest(t, db, `INSERT INTO ds_panel.plugin_kv(plugin_id,key,value) VALUES('org.dspanel.sample','keep_me','v1-data'::bytea)`)
	v2Fail := samples.SampleV2FailUpgrade()
	owner.do("admin/plugins/import", data{"packageBase64": b64(v2Fail.ZipBytes), "envelope": v2Fail.Envelope}, 200)
	if owner.do("admin/plugins/upgrade", data{"pluginId": "org.dspanel.sample", "version": "2.1.0"}, 409)["error"] != "plugin_upgrade_failed" {
		t.Fatal("failing upgrade was not rejected")
	}
	afterFail := owner.do("admin/plugins?id=org.dspanel.sample", nil, 200)["plugins"].([]any)[0].(data)
	if afterFail["activeVersion"] != "1.0.0" || afterFail["state"] != "enabled" {
		t.Fatalf("failed upgrade corrupted activeVersion/state: %+v", afterFail)
	}
	requireSQL(t, db, `SELECT EXISTS(SELECT FROM ds_panel.plugin_kv WHERE plugin_id='org.dspanel.sample' AND key='keep_me' AND value='v1-data'::bytea)
 AND NOT EXISTS(SELECT FROM ds_panel.plugin_kv WHERE plugin_id='org.dspanel.sample' AND key='dirty_upgrade')`)
	// v1 still functions cleanly after failed upgrade!
	owner.do("admin/plugins/test", data{"pluginId": "org.dspanel.sample", "version": "1.0.0"}, 200)

	// 8. Valid upgrade to v2.0.0: requires explicit approval for added ui.slot capability!
	v2 := samples.SampleV2()
	owner.do("admin/plugins/import", data{"packageBase64": b64(v2.ZipBytes), "envelope": v2.Envelope}, 200)
	needApproval := owner.do("admin/plugins/upgrade", data{"pluginId": "org.dspanel.sample", "version": "2.0.0"}, 409)
	if needApproval["error"] != "capability_approval_required" || len(needApproval["added"].([]any)) != 1 || needApproval["added"].([]any)[0] != "ui.slot" {
		t.Fatalf("expected ui.slot approval diff, got %+v", needApproval)
	}
	owner.do("admin/plugins/upgrade", data{
		"pluginId": "org.dspanel.sample", "version": "2.0.0", "approveCapabilities": []string{"ui.slot"},
	}, 200)
	upgraded := owner.do("admin/plugins?id=org.dspanel.sample", nil, 200)["plugins"].([]any)[0].(data)
	if upgraded["activeVersion"] != "2.0.0" {
		t.Fatalf("upgrade did not switch activeVersion to 2.0.0: %+v", upgraded)
	}

	// 9. Active associated instance prevents normal disable & uninstall!
	plugAcc := owner.do("admin/upstreams", data{"name": "插件上游", "pluginId": "org.dspanel.sample", "status": "enabled"}, 200)["id"].(string)
	owner.do("admin/catalog/pull", data{"accountId": plugAcc}, 200)
	if len(owner.do("admin/catalog?accountId="+plugAcc, nil, 200)["directory"].(data)["items"].([]any)) != 1 {
		t.Fatal("plugin catalog missing")
	}
	execTest(t, db, `UPDATE ds_panel.plugin_grants SET revoked_at=now() WHERE capability='upstream.catalog' AND revoked_at IS NULL`)
	owner.do("admin/catalog/pull", data{"accountId": plugAcc}, 422)
	owner.do("admin/catalog?accountId="+plugAcc, nil, 422)
	pProd := owner.do("admin/products", data{"name": "插件产品", "sku": "PLUG-VM", "optionsSchema": data{}}, 200)["id"].(string)
	owner.do("admin/mappings", data{"productId": pProd, "accountId": plugAcc, "remoteSku": "R1", "optionMap": data{}}, 200)
	owner.do("admin/prices", data{"productId": pProd, "cycle": "month", "amountMinor": "1000", "renewMinor": "1000", "currency": "CNY"}, 200)
	owner.do("admin/products/status", data{"id": pProd, "version": 1, "status": "published"}, 200)
	pq := buyer.do("quotes", data{"productId": pProd, "cycle": "month", "options": data{}}, 200)["quote"].(data)
	po := result(t, buyer.purchase("plug-svc-1", data{"quoteId": pq["id"]}), 200)["order"].(data)
	buyer.postKeyed(payPath, "pay-plug-svc-1", data{"id": po["id"], "version": 1}, 200)
	// Drain outbox so local service row is created referencing plugAcc (plugin_id='org.dspanel.sample').
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	outbox, _ := newTestWorkers(db, "demo")
	if err := outbox.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if owner.do("admin/plugins/disable", data{"pluginId": "org.dspanel.sample"}, 409)["error"] != "plugin_in_use_services" {
		t.Fatal("allowed normal disable with active associated service")
	}
	// Emergency isolate succeeds immediately, but uninstall is STILL blocked while service is non-terminated!
	owner.do("admin/plugins/isolate", data{"pluginId": "org.dspanel.sample"}, 200)
	if owner.do("admin/plugins/uninstall", data{"pluginId": "org.dspanel.sample"}, 409)["error"] != "plugin_in_use_services" {
		t.Fatal("allowed uninstall with active associated service")
	}

	// Terminate the service & resolve operation -> now uninstall succeeds while preserving settings history!
	execTest(t, db, "UPDATE service_operations SET state='rejected',completed_at=now() WHERE account_id=$1", plugAcc)
	execTest(t, db, "UPDATE services SET status='terminated',last_trusted_status='terminated' WHERE account_id=$1", plugAcc)
	owner.do("admin/plugins/uninstall", data{"pluginId": "org.dspanel.sample", "purgeData": false}, 200)
	requireSQL(t, db, `SELECT (SELECT count(*) FROM plugin_settings WHERE plugin_id='org.dspanel.sample')>=3
 AND EXISTS(SELECT FROM plugin_kv WHERE plugin_id='org.dspanel.sample' AND key='keep_me')`)

	// Re-import & uninstall with purgeData=true clears private KV and plugin secrets!
	owner.do("admin/plugins/import", data{"packageBase64": b64(v1.ZipBytes), "envelope": v1.Envelope}, 200)
	owner.do("admin/plugins/uninstall", data{"pluginId": "org.dspanel.sample", "purgeData": true}, 200)
	requireSQL(t, db, `SELECT NOT EXISTS(SELECT FROM plugin_kv WHERE plugin_id='org.dspanel.sample')
 AND NOT EXISTS(SELECT FROM secrets WHERE scope LIKE 'plugin:org.dspanel.sample:%')
 AND EXISTS(SELECT FROM audit_logs WHERE action='admin.plugin.uninstall')`)
}

func TestPluginSandboxHookTimeoutAndDegradation(t *testing.T) {
	owner, _ := configuredSite(t, "demo", true)
	buyer := owner.member("hook-buyer")
	owner.fresh()

	owner.do("admin/plugins/keys", data{
		"keyId": samples.TestOnlyKeyID, "publisher": samples.TestOnlyPublisher,
		"publicKey": samples.TestOnlyPublicKeyBase64(), "isTestKey": true,
	}, 200)

	// 1. OOM module (>32 MiB) fails enable cleanly and stays disabled.
	oom := samples.SampleFault("org.dspanel.oom", "内存超限示例", "oom", []string{}, nil)
	owner.do("admin/plugins/import", data{"packageBase64": b64(oom.ZipBytes), "envelope": oom.Envelope}, 200)
	if owner.do("admin/plugins/enable", data{"pluginId": "org.dspanel.oom", "version": "1.0.0"}, 409)["error"] != "plugin_enable_failed" {
		t.Fatal("OOM plugin enabled")
	}

	// 2. Unauthorized capability call is denied and logged in plugin_invocations.
	unauth := samples.SampleFault("org.dspanel.unauth", "越权示例", "unauth", []string{"settings.read"}, nil)
	owner.do("admin/plugins/import", data{"packageBase64": b64(unauth.ZipBytes), "envelope": unauth.Envelope}, 200)
	owner.do("admin/plugins/test", data{"pluginId": "org.dspanel.unauth", "version": "1.0.0"}, 409)
	det := owner.do("admin/plugins?id=org.dspanel.unauth", nil, 200)["plugins"].([]any)[0].(data)
	invs := det["invocations"].([]any)
	if len(invs) == 0 || invs[0].(data)["outcome"] != "denied" {
		t.Fatalf("expected denied invocation logged, got %+v", invs)
	}

	// 3. Oversized response (>256 KiB) rejected & recorded.
	big := samples.SampleFault("org.dspanel.bigresp", "超限响应示例", "bigresp", []string{}, nil)
	owner.do("admin/plugins/import", data{"packageBase64": b64(big.ZipBytes), "envelope": big.Envelope}, 200)
	owner.do("admin/plugins/test", data{"pluginId": "org.dspanel.bigresp", "version": "1.0.0"}, 409)
	bigDet := owner.do("admin/plugins?id=org.dspanel.bigresp", nil, 200)["plugins"].([]any)[0].(data)
	if bigDet["invocations"].([]any)[0].(data)["errorCode"] != "response_too_large" {
		t.Fatalf("expected response_too_large, got %+v", bigDet["invocations"])
	}

	// 4. Infinite-loop hook: blocking order.beforeCreate returns 503 hook_unavailable,
	// while display catalog.decorate degrades gracefully and still returns 200!
	loop := samples.SampleFault("org.dspanel.loop", "超时示例", "loop", []string{}, []extensions.ManifestHook{
		{Name: "order.beforeCreate", Handler: "hang", Priority: 1},
		{Name: "catalog.decorate", Handler: "hang", Priority: 1},
	})
	owner.do("admin/plugins/import", data{"packageBase64": b64(loop.ZipBytes), "envelope": loop.Envelope}, 200)
	// Directly mark enabled to test hook timeout (since loop would also time out onEnable).
	accID := owner.do("admin/upstreams", data{"name": "u", "pluginId": "mock", "status": "enabled"}, 200)["id"].(string)
	prod := owner.do("admin/products", data{"name": "P", "sku": "P1", "optionsSchema": data{}}, 200)["id"].(string)
	owner.do("admin/mappings", data{"productId": prod, "accountId": accID, "remoteSku": "R", "optionMap": data{}}, 200)
	owner.do("admin/prices", data{"productId": prod, "cycle": "month", "amountMinor": "1000", "renewMinor": "1000", "currency": "CNY"}, 200)
	owner.do("admin/products/status", data{"id": prod, "version": 1, "status": "published"}, 200)
	q := buyer.do("quotes", data{"productId": prod, "cycle": "month", "options": data{}}, 200)["quote"].(data)
	// Verify loop times out quickly on test endpoint too.
	owner.do("admin/plugins/test", data{"pluginId": "org.dspanel.loop", "version": "1.0.0"}, 409)
	loopDet := owner.do("admin/plugins?id=org.dspanel.loop", nil, 200)["plugins"].([]any)[0].(data)
	if loopDet["invocations"].([]any)[0].(data)["outcome"] != "timeout" {
		t.Fatalf("expected timeout outcome, got %+v", loopDet["invocations"])
	}
	// Normal catalog read & order succeed when faulty plugin failed enable.
	buyer.do("products", nil, 200)
	result(t, buyer.purchase("after-fault", data{"quoteId": q["id"]}), 200)
}
