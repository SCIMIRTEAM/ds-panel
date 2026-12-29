package httpapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/content"
	"ds-panel/internal/support"
)

func (b *browser) uploadFile(path, ticketID, messageID, filename string, contentBytes []byte, withCSRF bool) *httptest.ResponseRecorder {
	b.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("ticketId", ticketID)
	_ = mw.WriteField("messageId", messageID)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		b.t.Fatal(err)
	}
	_, _ = fw.Write(contentBytes)
	_ = mw.Close()

	r := httptest.NewRequest("POST", origin+"/api/v1/"+path, &buf)
	r.RemoteAddr = "127.0.0.1:52500"
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	if withCSRF {
		r.Header.Set("X-CSRF-Token", b.csrf)
	}
	return call(b.h, r)
}

func (b *browser) downloadRaw(path string) *httptest.ResponseRecorder {
	b.t.Helper()
	r := httptest.NewRequest("GET", origin+"/api/v1/"+path, nil)
	r.RemoteAddr = "127.0.0.1:52500"
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	return call(b.h, r)
}

func TestTicketsOwnershipIDORAttachmentsInternalNotesAndQueue(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	ctx := t.Context()

	// Enable open registration so we can create Alice, Bob and Support staff.
	owner.fresh()
	owner.do("admin/registration", data{"enabled": true}, 200)

	alice := owner.member("alice-tkt")
	bob := owner.member("bob-tkt")
	staff := owner.member("support-tkt")
	owner.do("admin/users/roles", data{"id": staff.id, "roles": []string{"support"}}, 200)
	staff = staff.another()
	staff.login()

	// Provision one mock service and one order owned by Alice.
	acc := owner.do("admin/upstreams", data{"name": "Mock Support Upstream", "pluginId": "mock", "status": "enabled", "syncMinutes": 15}, 200)
	accID := acc["id"].(string)
	prod := owner.do("admin/products", data{"sku": "SUP-1", "name": "工单测试云主机", "optionsSchema": data{}}, 200)
	prodID := prod["id"].(string)
	owner.do("admin/mappings", data{"productId": prodID, "accountId": accID, "remoteSku": "MOCK-S", "optionMap": data{}}, 200)
	owner.do("admin/prices", data{"productId": prodID, "cycle": "month", "amountMinor": "2000", "renewMinor": "2000", "currency": "CNY"}, 200)
	owner.do("admin/products/status", data{"id": prodID, "version": 1, "status": "published"}, 200)

	// Alice tops up and purchases.
	topReq := local("POST", "/api/v1/me/wallet/topup", `{"amountMinor":"5000"}`)
	topReq.Header.Set("Content-Type", "application/json")
	topReq.Header.Set("Idempotency-Key", "tkt-topup-1")
	topReq.AddCookie(alice.cookie)
	topReq.Header.Set("X-CSRF-Token", alice.csrf)
	if w := call(alice.h, topReq); w.Code != 200 {
		t.Fatalf("alice topup failed: %d %s", w.Code, w.Body.String())
	}
	quote := alice.do("quotes", data{"productId": prodID, "cycle": "month", "options": data{}}, 200)["quote"].(data)
	ordReq := local("POST", "/api/v1/orders", `{"quoteId":"`+quote["id"].(string)+`"}`)
	ordReq.Header.Set("Content-Type", "application/json")
	ordReq.Header.Set("Idempotency-Key", "tkt-ord-1")
	ordReq.AddCookie(alice.cookie)
	ordReq.Header.Set("X-CSRF-Token", alice.csrf)
	ordW := call(alice.h, ordReq)
	if ordW.Code != 200 {
		t.Fatalf("alice order failed: %d %s", ordW.Code, ordW.Body.String())
	}
	var ordRes data
	_ = json.Unmarshal(ordW.Body.Bytes(), &ordRes)
	aliceOrderID := ordRes["order"].(data)["id"].(string)

	payReq := local("POST", "/api/v1/orders/balance", `{"id":"`+aliceOrderID+`","version":1}`)
	payReq.Header.Set("Content-Type", "application/json")
	payReq.Header.Set("Idempotency-Key", "tkt-pay-1")
	payReq.AddCookie(alice.cookie)
	payReq.Header.Set("X-CSRF-Token", alice.csrf)
	if w := call(alice.h, payReq); w.Code != 200 {
		t.Fatalf("alice pay failed: %d %s", w.Code, w.Body.String())
	}
	// Drain outbox + upstream worker so Alice's service is provisioned.
	drainAll(t, db, "demo")
	svcs := alice.do("services", nil, 200)["services"].([]any)
	if len(svcs) != 1 {
		t.Fatalf("expected 1 alice service, got %d", len(svcs))
	}
	aliceServiceID := svcs[0].(data)["id"].(string)

	// 1. Cross-user target association MUST fail (Bob cannot attach Alice's service or order).
	bob.do("tickets", data{"subject": "Hijack service", "body": "attempt", "serviceId": aliceServiceID}, 403)
	bob.do("tickets", data{"subject": "Hijack order", "body": "attempt", "orderId": aliceOrderID}, 403)

	// 2. Alice opens a ticket from her own service & order.
	created := alice.do("tickets", data{
		"subject":   "实例网络排查",
		"body":      "我的实例无法连通，已附截图。",
		"category":  "technical",
		"priority":  "high",
		"serviceId": aliceServiceID,
		"orderId":   aliceOrderID,
	}, 201)
	ticketID := created["ticket"].(data)["id"].(string)
	firstMsgID := created["message"].(data)["id"].(string)

	// 3. Attachment security checks: valid PNG succeeds; dangerous HTML/SVG/EXE, missing CSRF, oversize & quota rejected.
	pngBytes := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d}, bytes.Repeat([]byte("P"), 64)...)
	upW := alice.uploadFile("tickets/attachments", ticketID, firstMsgID, "../../截图.png", pngBytes, true)
	if upW.Code != 201 {
		t.Fatalf("valid PNG upload failed: %d %s", upW.Code, upW.Body.String())
	}
	var upObj data
	_ = json.Unmarshal(upW.Body.Bytes(), &upObj)
	aliceAttID := upObj["attachment"].(data)["id"].(string)

	// Verify missing CSRF is blocked.
	if w := alice.uploadFile("tickets/attachments", ticketID, firstMsgID, "nocsrf.png", pngBytes, false); w.Code != 403 {
		t.Fatalf("expected 403 without CSRF, got %d", w.Code)
	}
	// Verify dangerous payloads are rejected.
	for name, payload := range map[string][]byte{
		"fake.txt": []byte("<html><script>alert(1)</script></html>"),
		"img.png":  []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`),
		"bin.txt":  []byte("MZ\x90\x00\x03\x00"),
	} {
		if w := alice.uploadFile("tickets/attachments", ticketID, firstMsgID, name, payload, true); w.Code != 400 {
			t.Fatalf("expected dangerous attachment %s to fail with 400, got %d", name, w.Code)
		}
	}
	// Verify oversize (> 5 MiB) rejected with 413.
	if w := alice.uploadFile("tickets/attachments", ticketID, firstMsgID, "huge.txt", bytes.Repeat([]byte("a"), support.MaxAttachmentBytes+10), true); w.Code != 413 {
		t.Fatalf("expected 413 for >5MiB attachment, got %d", w.Code)
	}
	// Verify per-message quota (already 1 uploaded; 4 more succeed, 6th returns 409).
	for i := 0; i < 4; i++ {
		if w := alice.uploadFile("tickets/attachments", ticketID, firstMsgID, "ok.txt", []byte("plain log line\n"), true); w.Code != 201 {
			t.Fatalf("upload %d failed: %d %s", i+2, w.Code, w.Body.String())
		}
	}
	if w := alice.uploadFile("tickets/attachments", ticketID, firstMsgID, "sixth.txt", []byte("sixth log\n"), true); w.Code != 409 {
		t.Fatalf("expected 409 attachment_limit_exceeded on 6th file, got %d", w.Code)
	}

	// Verify static exposure is impossible (no /attachments/ route).
	var storageKey string
	if err := db.QueryRowContext(ctx, `SELECT storage_key FROM attachments WHERE id=$1`, aliceAttID).Scan(&storageKey); err != nil {
		t.Fatal(err)
	}
	staticReq := httptest.NewRequest("GET", origin+"/attachments/"+storageKey, nil)
	staticReq.RemoteAddr = "127.0.0.1:52500"
	if w := call(alice.h, staticReq); w.Code == 200 {
		t.Fatal("attachment must never be statically exposed")
	}

	// 4. Alice downloads her own attachment and verifies strict security headers.
	dlW := alice.downloadRaw("tickets/attachments/" + aliceAttID)
	if dlW.Code != 200 {
		t.Fatalf("alice download failed: %d", dlW.Code)
	}
	if !bytes.Equal(dlW.Body.Bytes(), pngBytes) {
		t.Fatal("downloaded attachment bytes mismatch")
	}
	if !strings.HasPrefix(dlW.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("bad Content-Disposition: %q", dlW.Header().Get("Content-Disposition"))
	}
	if dlW.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff: %q", dlW.Header().Get("X-Content-Type-Options"))
	}
	if dlW.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("bad attachment CSP: %q", dlW.Header().Get("Content-Security-Policy"))
	}

	// 5. Cross-user IDOR checks (Bob & anonymous).
	if list := bob.do("tickets", nil, 200)["tickets"].([]any); len(list) != 0 {
		t.Fatalf("bob must not see alice tickets, got %d", len(list))
	}
	bob.do("tickets?id="+ticketID, nil, 403)
	bob.do("tickets/reply", data{"ticketId": ticketID, "body": "cross user"}, 403)
	bob.do("tickets/state", data{"ticketId": ticketID, "version": 1, "action": "close"}, 403)
	if w := bob.downloadRaw("tickets/attachments/" + aliceAttID); w.Code != 403 {
		t.Fatalf("expected 403 for cross-user attachment download, got %d", w.Code)
	}
	anonDl := httptest.NewRequest("GET", origin+"/api/v1/tickets/attachments/"+aliceAttID, nil)
	anonDl.RemoteAddr = "127.0.0.1:52500"
	if w := call(alice.h, anonDl); w.Code != 401 {
		t.Fatalf("expected 401 for unauthenticated attachment download, got %d", w.Code)
	}
	// Ordinary user cannot post internal notes or access admin ticket queue.
	alice.do("tickets/reply", data{"ticketId": ticketID, "body": "sneak", "visibility": "internal"}, 403)
	alice.do("admin/tickets", nil, 403)

	// 6. Support queue filtering, assignment, internal note + internal attachment isolation, public reply, close/reopen.
	staff.do("admin/tickets?sort=evil_sql", nil, 400)
	staff.do("admin/tickets?unknown=1", nil, 400)
	qRes := staff.do("admin/tickets?state=open&assignee=unassigned&priority=high&sort=priority&direction=desc", nil, 200)
	qList := qRes["tickets"].([]any)
	if len(qList) != 1 || qList[0].(data)["id"].(string) != ticketID {
		t.Fatalf("unexpected support queue: %+v", qList)
	}
	assigned := staff.do("admin/tickets/assign", data{"ticketId": ticketID, "version": 1, "assigneeId": staff.id}, 200)["ticket"].(data)
	if assigned["assigneeId"] != staff.id {
		t.Fatalf("assign did not persist: %+v", assigned)
	}

	// Add internal note + internal attachment.
	noteRes := staff.do("admin/tickets/reply", data{
		"ticketId":   ticketID,
		"body":       "INTERNAL-SECRET-NOTE-9981: check upstream route",
		"visibility": "internal",
	}, 200)
	noteMsgID := noteRes["message"].(data)["id"].(string)
	intBlob := []byte("INTERNAL-ONLY-DIAGNOSTIC-DATA-77")
	intUpW := staff.uploadFile("admin/tickets/attachments", ticketID, noteMsgID, "internal-diag.txt", intBlob, true)
	if intUpW.Code != 201 {
		t.Fatalf("internal attachment upload failed: %d %s", intUpW.Code, intUpW.Body.String())
	}
	var intUpObj data
	_ = json.Unmarshal(intUpW.Body.Bytes(), &intUpObj)
	internalAttID := intUpObj["attachment"].(data)["id"].(string)

	// Alice MUST NOT see internal note or internal attachment in API response OR download it!
	aliceViewW := alice.send("GET", "tickets?id="+ticketID, nil)
	if aliceViewW.Code != 200 {
		t.Fatalf("alice get ticket failed: %d", aliceViewW.Code)
	}
	rawAliceJSON := aliceViewW.Body.String()
	for _, secret := range []string{"INTERNAL-SECRET-NOTE-9981", `"internal"`, internalAttID, "internal-diag.txt"} {
		if strings.Contains(rawAliceJSON, secret) {
			t.Fatalf("LEAK: user ticket API exposed %q: %s", secret, rawAliceJSON)
		}
	}
	if w := alice.downloadRaw("tickets/attachments/" + internalAttID); w.Code != 403 {
		t.Fatalf("LEAK: user must not download internal-note attachment, got %d", w.Code)
	}
	// Support staff CAN download the internal attachment.
	if w := staff.downloadRaw("tickets/attachments/" + internalAttID); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), intBlob) {
		t.Fatalf("staff internal attachment download failed: %d", w.Code)
	}

	// Support staff sends public reply (including XSS probe text stored strictly as plain text).
	pubReply := staff.do("admin/tickets/reply", data{
		"ticketId":   ticketID,
		"body":       "已为您定位问题 <script>alert('xss')</script>，请重试连接。",
		"visibility": "public",
	}, 200)["ticket"].(data)
	if pubReply["state"] != "pending_user" {
		t.Fatalf("expected pending_user after staff public reply, got %v", pubReply["state"])
	}
	// Alice sees the public reply and closes the ticket.
	aliceTkt := alice.do("tickets?id="+ticketID, nil, 200)["ticket"].(data)
	msgs := aliceTkt["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 public messages for alice (excluding internal note), got %d", len(msgs))
	}
	closedTkt := alice.do("tickets/state", data{"ticketId": ticketID, "version": int(aliceTkt["version"].(float64)), "action": "close"}, 200)["ticket"].(data)
	if closedTkt["state"] != "closed" {
		t.Fatalf("expected closed state, got %v", closedTkt["state"])
	}
	// Closed ticket rejects public reply and user reopen; staff can reopen.
	alice.do("tickets/reply", data{"ticketId": ticketID, "body": "after close"}, 409)
	alice.do("tickets/state", data{"ticketId": ticketID, "version": int(closedTkt["version"].(float64)), "action": "reopen"}, 403)
	reopened := staff.do("admin/tickets/state", data{"ticketId": ticketID, "version": int(closedTkt["version"].(float64)), "action": "reopen"}, 200)["ticket"].(data)
	if reopened["state"] != "open" {
		t.Fatalf("expected open after staff reopen, got %v", reopened["state"])
	}

	// Verify audit logs captured all ticket mutations.
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_logs WHERE action LIKE 'ticket.%'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount < 6 {
		t.Fatalf("expected >= 6 ticket audit entries, got %d", auditCount)
	}
}

func TestAnnouncementsAudienceSchedulingWithdrawAndAdminOverview(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	db.SetMaxOpenConns(1)
	execTest(t, db, "SET search_path TO ds_panel,pg_catalog")
	ctx := t.Context()

	owner.fresh()
	owner.do("admin/registration", data{"enabled": true}, 200)
	alice := owner.member("alice-ann")
	ops := owner.member("ops-ann")
	sup := owner.member("sup-ann")
	owner.do("admin/users/roles", data{"id": ops.id, "roles": []string{"operations"}}, 200)
	owner.do("admin/users/roles", data{"id": sup.id, "roles": []string{"support"}}, 200)
	ops = ops.another()
	ops.login()
	sup = sup.another()
	sup.login()

	// RBAC boundaries: ordinary user has neither content.manage nor overview.read; support has overview.read but not content.manage.
	alice.do("admin/announcements", nil, 403)
	alice.do("admin/overview", nil, 403)
	sup.do("admin/announcements", nil, 403)
	sup.do("admin/overview", nil, 200)

	// Ops creates: draft, public published, authenticated pinned published, and future scheduled public announcement.
	now := time.Now().UTC()
	ops.do("admin/announcements", data{
		"title": "草稿公告", "body": "不应对外展示", "audience": "public", "action": "draft",
	}, 200)
	pubAnn := ops.do("admin/announcements", data{
		"title": "公开维护公告 <img src=x onerror=alert(1)>", "body": "全站维护说明", "audience": "public", "pinned": false, "action": "publish",
	}, 200)["announcement"].(data)
	authAnn := ops.do("admin/announcements", data{
		"title": "登录用户置顶通知", "body": "仅已登录用户可见", "audience": "authenticated", "pinned": true, "action": "publish",
	}, 200)["announcement"].(data)
	schedAnn := ops.do("admin/announcements", data{
		"title": "定时上线公告", "body": "定时生效正文", "audience": "public", "pinned": true, "action": "schedule",
		"publishAt": now.Add(2 * time.Hour).Format(time.RFC3339),
		"expireAt":  now.Add(4 * time.Hour).Format(time.RFC3339),
	}, 200)["announcement"].(data)
	if schedAnn["state"] != "scheduled" {
		t.Fatalf("expected scheduled state, got %v", schedAnn["state"])
	}

	// Invalid window expire_at <= publish_at rejected.
	ops.do("admin/announcements", data{
		"title": "Bad", "body": "bad", "audience": "public", "action": "schedule",
		"publishAt": now.Add(2 * time.Hour).Format(time.RFC3339),
		"expireAt":  now.Add(1 * time.Hour).Format(time.RFC3339),
	}, 400)

	// Anonymous visitor sees ONLY public published announcement (not draft, not authenticated, not future scheduled).
	anonReq := httptest.NewRequest("GET", origin+"/api/v1/announcements", nil)
	anonReq.RemoteAddr = "127.0.0.1:52500"
	anonW := call(owner.h, anonReq)
	if anonW.Code != 200 {
		t.Fatalf("anonymous announcements failed: %d", anonW.Code)
	}
	var anonRes data
	_ = json.Unmarshal(anonW.Body.Bytes(), &anonRes)
	anonList := anonRes["announcements"].([]any)
	if len(anonList) != 1 || anonList[0].(data)["id"] != pubAnn["id"] {
		t.Fatalf("anonymous should only see pubAnn, got %+v", anonList)
	}

	// Authenticated Alice sees pinned authAnn first, then pubAnn.
	aliceList := alice.do("announcements", nil, 200)["announcements"].([]any)
	if len(aliceList) != 2 || aliceList[0].(data)["id"] != authAnn["id"] || aliceList[1].(data)["id"] != pubAnn["id"] {
		t.Fatalf("alice expected [authAnn(pinned), pubAnn], got %+v", aliceList)
	}

	// Alice opens 1 ticket so Admin Overview aggregates real ticket + announcement + order counts.
	alice.do("tickets", data{"subject": "概览统计验证", "body": "测试统计", "category": "general"}, 201)

	ov := ops.do("admin/overview", nil, 200)["overview"].(data)
	if int(ov["openTickets"].(float64)) != 1 || int(ov["unassignedTickets"].(float64)) != 1 {
		t.Fatalf("overview ticket counts wrong: %+v", ov)
	}
	if int(ov["activeAnnouncements"].(float64)) != 2 || int(ov["scheduledAnnouncements"].(float64)) != 1 || int(ov["publicAnnouncements"].(float64)) != 1 {
		t.Fatalf("overview announcement counts wrong: %+v", ov)
	}

	// Withdraw pubAnn -> immediately disappears for anonymous & authenticated.
	ops.do("admin/announcements/withdraw", data{"id": pubAnn["id"], "version": int(pubAnn["version"].(float64))}, 200)
	anonW2 := call(owner.h, anonReq)
	var anonRes2 data
	_ = json.Unmarshal(anonW2.Body.Bytes(), &anonRes2)
	if len(anonRes2["announcements"].([]any)) != 0 {
		t.Fatalf("withdrawn announcement still visible to anonymous: %+v", anonRes2)
	}

	// Deterministic scheduled launch & expiry verification via content.Store.SyncSchedule.
	cnt := content.Store{DB: db}
	pubN, expN, err := cnt.SyncSchedule(ctx, now.Add(3*time.Hour))
	if err != nil || pubN != 1 || expN != 0 {
		t.Fatalf("expected scheduled announcement to publish at +3h, got (%d,%d,%v)", pubN, expN, err)
	}
	pubN, expN, err = cnt.SyncSchedule(ctx, now.Add(5*time.Hour))
	if err != nil || pubN != 0 || expN != 1 {
		t.Fatalf("expected scheduled announcement to expire at +5h, got (%d,%d,%v)", pubN, expN, err)
	}

	// Verify strict whitelisted operational filtering on admin/announcements & admin/orders.
	ops.do("admin/announcements?audience=authenticated&sort=publish_at&direction=asc", nil, 200)
	ops.do("admin/announcements?sort=invalid_col", nil, 400)
	ops.do("admin/orders?status=unpaid&delivery=not_required&sort=amount_minor&direction=desc", nil, 200)
	ops.do("admin/orders?sort=injected", nil, 422)

	// Sanity check unused io import avoidance not needed; ensure zero error on audit check.
	var annAudit int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM audit_logs WHERE action LIKE 'announcement.%'`).Scan(&annAudit); err != nil {
		t.Fatal(err)
	}
	if annAudit < 4 {
		t.Fatalf("expected >= 4 announcement audit entries, got %d", annAudit)
	}
}
