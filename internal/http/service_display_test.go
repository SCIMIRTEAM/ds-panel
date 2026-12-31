package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
)

func hasString(list []any, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestInstanceDisplayAndOptionalOperations(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("displaybuyer")
	buyer.postKeyed(creditPath, "disp-fund-1", topup("50000"), 200)
	_, prodID := setupMockProduct(owner, mock.ModeImmediate)
	buyAndPay(buyer, prodID, "disp-buy-1")
	drainAll(t, db, "demo")

	svcs := buyer.do("services", nil, 200)["services"].([]any)
	if len(svcs) != 1 {
		t.Fatalf("expected 1 service, got %d", len(svcs))
	}
	id := svcs[0].(data)["id"].(string)

	detail := buyer.doMethod("GET", "services/"+id, nil, 200)
	if detail["id"] != id {
		t.Fatalf("detail missing top-level id: %v", detail)
	}
	if detail["cpu"].(float64) == 0 || detail["ip"] == "" || detail["username"] == "" || detail["password"] == "" {
		t.Fatalf("live host detail incomplete: %v", detail)
	}
	actions := detail["actions"].([]any)
	for _, want := range []string{"on", "off", "reboot", "hard_off", "hard_reboot", "vnc", "reinstall", "crack_pass"} {
		if !hasString(actions, want) {
			t.Fatalf("missing action %s in %v", want, actions)
		}
	}
	power := detail["power"].(data)
	if power["status"] != "on" {
		t.Fatalf("expected power on, got %v", power)
	}

	// Power off with idempotent replay: remote mutation only runs once.
	off1 := buyer.postKeyed("services/"+id+"/power", "pw-off-001", data{"action": "off"}, 200)
	off2 := buyer.postKeyed("services/"+id+"/power", "pw-off-001", data{"action": "off"}, 200)
	if off1["operation"].(data)["id"] != off2["operation"].(data)["id"] || off2["replay"] != true {
		t.Fatalf("power idempotent replay failed: %v / %v", off1, off2)
	}
	afterOff := buyer.doMethod("GET", "services/"+id, nil, 200)
	if afterOff["power"].(data)["status"] != "off" {
		t.Fatalf("expected power off, got %v", afterOff["power"])
	}
	buyer.doMethod("POST", "services/"+id+"/power", data{"action": "on"}, 200)
	buyer.doMethod("POST", "services/"+id+"/power", data{"action": "invalid_action"}, 422)

	// Reset password and read it back on owner detail only.
	buyer.doMethod("POST", "services/"+id+"/password", data{"password": "NewSecret#9"}, 200)
	afterPw := buyer.doMethod("GET", "services/"+id, nil, 200)
	if afterPw["password"] != "NewSecret#9" {
		t.Fatalf("password was not updated by mock adapter: %v", afterPw["password"])
	}
	buyer.doMethod("POST", "services/"+id+"/password", data{"password": "x"}, 422)

	// OS list and reinstall.
	osRes := buyer.doMethod("GET", "services/"+id+"/os", nil, 200)
	if len(osRes["items"].([]any)) < 2 {
		t.Fatalf("expected OS list: %v", osRes)
	}
	buyer.doMethod("POST", "services/"+id+"/reinstall", data{"osId": "debian-12", "password": "Reinstall#7", "confirm": true}, 200)
	afterRe := buyer.doMethod("GET", "services/"+id, nil, 200)
	if !strings.Contains(afterRe["os"].(string), "Debian") || afterRe["password"] != "Reinstall#7" {
		t.Fatalf("reinstall did not apply OS/password: os=%v", afterRe["os"])
	}

	// VNC page mode and monitor short cache.
	vnc := buyer.doMethod("POST", "services/"+id+"/vnc", data{}, 200)
	if vnc["mode"] != "page" || vnc["url"] == "" {
		t.Fatalf("unexpected VNC response: %v", vnc)
	}
	m1 := buyer.doMethod("GET", "services/"+id+"/monitor?metric=cpu&range=1h", nil, 200)
	m2 := buyer.doMethod("GET", "services/"+id+"/monitor?metric=cpu&range=1h", nil, 200)
	if len(m1["points"].([]any)) < 10 || m2["cached"] != true {
		t.Fatalf("monitor cache failed: cached=%v", m2["cached"])
	}
	buyer.doMethod("GET", "services/"+id+"/monitor?metric=bad&range=1h", nil, 422)
	buyer.doMethod("GET", "services/"+id+"/monitor?metric=cpu&range=3h", nil, 422)

	logs := buyer.doMethod("GET", "services/"+id+"/logs", nil, 200)
	rawLogs, _ := json.Marshal(logs)
	if len(logs["items"].([]any)) == 0 || strings.Contains(string(rawLogs), "NewSecret#9") || strings.Contains(string(rawLogs), "Reinstall#7") {
		t.Fatalf("logs missing entries or leaked password: %s", rawLogs)
	}

	// Cross-user ownership and admin permission boundaries.
	other := owner.member("otherviewer")
	other.doMethod("GET", "services/"+id, nil, 404)
	other.doMethod("POST", "services/"+id+"/power", data{"action": "off"}, 404)
	other.doMethod("GET", "services/"+id+"/monitor?metric=cpu&range=1h", nil, 404)
	other.doMethod("POST", "services/"+id+"/vnc", data{}, 404)
	buyer.doMethod("GET", "admin/services/"+id, nil, 403)
	buyer.doMethod("POST", "admin/services/"+id+"/power", data{"action": "off"}, 403)
	ownerDetail := owner.doMethod("GET", "admin/services/"+id, nil, 200)
	if p, ok := ownerDetail["password"].(string); ok && p != "" {
		t.Fatal("admin detail should not return login password")
	}
	owner.doMethod("POST", "admin/services/"+id+"/power", data{"action": "reboot"}, 200)

	// Upstream manual sync updates last sync status.
	accID := ""
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	if err := db.QueryRow(`SELECT account_id::text FROM services WHERE id='` + id + `'`).Scan(&accID); err != nil {
		t.Fatal(err)
	}
	syncRes := owner.do("admin/services/sync", data{"serviceId": id}, 200)
	if syncRes["queued"] != true {
		t.Fatalf("manual service sync failed: %v", syncRes)
	}
	adminList := owner.do("admin/services", nil, 200)["services"].([]any)
	foundSync := false
	for _, row := range adminList {
		sv := row.(data)
		if sv["id"] == id && sv["lastSyncAt"] != nil && sv["lastSyncResult"] == "ok" {
			foundSync = true
		}
	}
	if !foundSync {
		t.Fatal("admin list did not expose last sync time and result")
	}
	up := owner.do("admin/upstreams", nil, 200)["upstreams"].([]any)
	capsFound := false
	for _, row := range up {
		if row.(data)["id"] == accID {
			capsFound = true
		}
	}
	if !capsFound {
		t.Fatal("upstream list missing account")
	}
}

func TestInstanceOptionalUnsupportedAndAdminSync(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("restbuyer")
	buyer.postKeyed(creditPath, "rest-fund-1", topup("50000"), 200)

	var restAcc string
	if err := db.QueryRow(`INSERT INTO ds_panel.upstream_accounts(name,plugin_id,status) VALUES('通用接口源','generic-rest','enabled') RETURNING id::text`).Scan(&restAcc); err != nil {
		t.Fatal(err)
	}
	prod := owner.do("admin/products", data{
		"name": "通用接口云主机", "sku": "REST-VM-1", "optionsSchema": data{"区域": []string{"一区"}},
	}, 200)["id"].(string)
	owner.do("admin/mappings", data{
		"productId": prod, "accountId": restAcc, "remoteSku": "REST-1", "optionMap": data{"区域": "region"},
	}, 200)
	owner.do("admin/prices", data{
		"productId": prod, "cycle": "month", "amountMinor": "2000", "renewMinor": "2000", "currency": "CNY",
	}, 200)
	owner.do("admin/products/status", data{"id": prod, "version": 1, "status": "published"}, 200)
	buyAndPay(buyer, prod, "rest-buy-1")

	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	db.SetMaxOpenConns(1)
	if err := (platform.Worker{DB: db}).Drain(t.Context()); err != nil {
		t.Fatalf("outbox drain failed: %v", err)
	}
	var serviceID string
	if err := db.QueryRow(`SELECT id::text FROM ds_panel.services WHERE product_id=$1`, prod).Scan(&serviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE ds_panel.service_operations SET state='rejected',result_outcome='rejected',lease_until=NULL,completed_at=now() WHERE service_id=$1 AND state IN ('queued','running','pending','checking','uncertain','manual')`, serviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE ds_panel.services SET remote_id='rest-remote-9',status='active',last_trusted_status='active' WHERE id=$1`, serviceID); err != nil {
		t.Fatal(err)
	}

	buyer.doMethod("GET", "services/"+serviceID+"/os", nil, 409)
	buyer.doMethod("POST", "services/"+serviceID+"/vnc", data{}, 409)
	buyer.doMethod("GET", "services/"+serviceID+"/monitor?metric=cpu&range=1h", nil, 409)
	pwRes := buyer.sendMethod("POST", "services/"+serviceID+"/power", data{"action": "reboot"})
	if pwRes.Code != 409 || !strings.Contains(pwRes.Body.String(), "operation_unsupported") {
		t.Fatalf("expected unsupported power, got %d %s", pwRes.Code, pwRes.Body.String())
	}
	buyer.doMethod("POST", "services/"+serviceID+"/reinstall", data{"osId": "os-1"}, 409)
	buyer.doMethod("POST", "services/"+serviceID+"/password", data{"password": "Another#1"}, 409)

	// Detail still renders locally with unsupported buttons hidden.
	detail := buyer.doMethod("GET", "services/"+serviceID, nil, 200)
	acts, _ := detail["actions"].([]any)
	if detail["id"] != serviceID || len(acts) != 0 {
		t.Fatalf("unsupported detail should render with empty actions: %v", detail)
	}

	// Manual catalog/account sync failure records last sync error and next sync time.
	syncFail := owner.sendMethod("POST", "admin/upstreams/sync", data{"accountId": restAcc})
	if syncFail.Code < 400 {
		t.Fatalf("expected failing upstream sync, got %d", syncFail.Code)
	}
	up := owner.do("admin/upstreams", nil, 200)["upstreams"].([]any)
	foundFail := false
	for _, item := range up {
		u := item.(data)
		if u["id"] == restAcc && u["lastSyncStatus"] == "failed" && u["lastSyncError"] != "" && u["nextSyncAt"] != nil {
			foundFail = true
		}
	}
	if !foundFail {
		t.Fatal("failed account sync status was not persisted")
	}
}

func TestScheduledDetailSyncAndStatusAudit(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	buyer := owner.member("synccron")
	buyer.postKeyed(creditPath, "cron-fund-1", topup("50000"), 200)
	_, prodID := setupMockProduct(owner, mock.ModeImmediate)
	buyAndPay(buyer, prodID, "cron-buy-1")
	drainAll(t, db, "demo")

	var serviceID string
	if err := db.QueryRow(`SELECT id::text FROM ds_panel.services LIMIT 1`).Scan(&serviceID); err != nil {
		t.Fatal(err)
	}
	_, w := newTestWorkers(db, "demo")

	// Seed checkpoint timestamps, then make them due and run the 5-minute sync.
	if err := w.RunDetailSync(t.Context()); err != nil {
		t.Fatal(err)
	}
	execTest(t, db, `UPDATE ds_panel.services SET ip='' WHERE id='`+serviceID+`'`)
	execTest(t, db, `UPDATE ds_panel.worker_checkpoints SET next_run_at=now()-interval '1 second' WHERE name='detail-sync'`)
	if err := w.RunDetailSync(t.Context()); err != nil {
		t.Fatal(err)
	}
	var ip string
	if err := db.QueryRow(`SELECT ip FROM ds_panel.services WHERE id=$1`, serviceID).Scan(&ip); err != nil || !strings.HasPrefix(ip, "192.0.2.") {
		t.Fatalf("detail sync did not refresh IP: %q %v", ip, err)
	}

	// Create an upstream expiry/status divergence and force the 60-minute audit due.
	if err := w.RunStatusAudit(t.Context()); err != nil {
		t.Fatal(err)
	}
	execTest(t, db, `UPDATE ds_panel.mock_instances SET status='suspended',raw_status='paused' WHERE account_id=(SELECT account_id FROM ds_panel.services WHERE id='`+serviceID+`') AND remote_id=(SELECT remote_id FROM ds_panel.services WHERE id='`+serviceID+`')`)
	execTest(t, db, `UPDATE ds_panel.worker_checkpoints SET next_run_at=now()-interval '1 second' WHERE name='status-audit'`)
	if err := w.RunStatusAudit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var localStatus string
	var auditCount int
	if err := db.QueryRow(`SELECT status FROM ds_panel.services WHERE id=$1`, serviceID).Scan(&localStatus); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM ds_panel.audit_logs WHERE action='service.status_audit' AND target=$1`, serviceID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if localStatus != upstream.StatusActive || auditCount == 0 {
		t.Fatalf("status audit must only log: local=%s audits=%d", localStatus, auditCount)
	}
}
