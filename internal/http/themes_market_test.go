package httpapi

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ds-panel/extensions/samples"
	"ds-panel/internal/extensions"
)

const marketPath = "admin/plugins/market"

func registerThemeKey(b *browser) ed25519.PrivateKey {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		b.t.Fatal(err)
	}
	b.fresh()
	b.do("admin/plugins/keys", data{"keyId": "tide", "publisher": samples.TestOnlyPublisher, "publicKey": b64(pub), "isTestKey": true}, 200)
	return priv
}

func TestMarketThemesAndSlots(t *testing.T) {
	owner, db := installed(t)
	user := owner.member("reader")
	priv := registerThemeKey(owner)
	t1, t2, t3 := samples.ThemeBundle("1.0.0", priv), samples.ThemeBundle("1.1.0", priv), samples.ThemeBundle("2.0.0", priv)
	e1, e2, e3 := samples.Entry(t1), samples.Entry(t2), samples.Entry(t3)
	e3.API = "^2.0.0"
	release := func(b samples.Bundle) data {
		return data{"id": b.Manifest.ID, "version": b.Manifest.Version, "publisher": b.Manifest.Publisher, "packageBase64": b64(b.ZipBytes)}
	}
	target := func(b samples.Bundle) data { return data{"pluginId": b.Manifest.ID, "version": b.Manifest.Version} }
	local := func(b samples.Bundle) data { return data{"packageBase64": b64(b.ZipBytes), "envelope": b.Envelope} }
	refresh := func(c extensions.Catalog, status int) { owner.do(marketPath+"/refresh", data{"catalog": c}, status) }
	entries := func() []any { return owner.do(marketPath, nil, 200)["entries"].([]any) }
	user.do(marketPath, nil, 403)
	user.do("admin/plugins/preview", target(t1), 403)
	owner.do(marketPath+"/refresh", data{}, 409)
	owner.do(marketPath+"/config", data{"mode": "offline", "catalogKey": "tide"}, 200)
	noCSRF := *owner
	noCSRF.csrf = ""
	noCSRF.do(marketPath+"/config", data{"mode": "off"}, 403)
	c := samples.SignedCatalog(priv, e1, e2, e3)
	c.Entries[0].Revoked = true
	refresh(c, 422)
	bad := e1
	bad.Size++
	refresh(samples.SignedCatalog(priv, bad), 422)
	refresh(samples.SignedCatalog(priv, e1, e1), 422)
	bad = e2
	bad.Capabilities = []string{}
	refresh(samples.SignedCatalog(priv, bad), 200)
	owner.do(marketPath+"/install", release(t2), 422)
	bad = e1
	bad.Core = "^9.0.0"
	refresh(samples.SignedCatalog(priv, bad), 200)
	owner.do(marketPath+"/review", release(t1), 409)
	refresh(samples.SignedCatalog(priv, e1, e2, e3), 200)
	if len(entries()) != 3 {
		t.Fatal("missing signed metadata")
	}
	owner.do(marketPath+"/review", release(t3), 409)
	owner.do(marketPath+"/review", release(t1), 200)
	requireSQL(t, db, "SELECT count(*)=0 FROM ds_panel.plugins")
	owner.do(marketPath+"/install", release(t1), 200)
	requireSQL(t, db, "SELECT state='installed' AND active_version IS NULL FROM ds_panel.plugins")
	preview := owner.do("admin/plugins/preview", target(t1), 200)["theme"].(data)
	if preview["light"] == nil || preview["dark"] == nil || owner.do("appearance", nil, 200)["theme"] != nil {
		t.Fatal("preview escaped")
	}
	owner.do("admin/plugins/enable", target(t1), 200)
	if user.do("appearance", nil, 200)["theme"] == nil {
		t.Fatal("theme not active")
	}
	for _, mode := range []string{"dark", "light", "system"} {
		user.do("auth/theme", data{"theme": mode}, 204)
		if user.do("auth/session", nil, 200)["account"].(data)["theme"] != mode {
			t.Fatal("lost theme mode")
		}
	}
	user.do("auth/theme", data{"theme": "other"}, 403)
	list := entries()
	update := list[1].(data)
	if update["updateFrom"] != "1.0.0" || update["added"].([]any)[0] != "ui.slot" || list[2].(data)["compatible"] != false {
		t.Fatalf("update mismatch %v", list)
	}
	owner.do(marketPath+"/install", release(t2), 200)
	owner.do("admin/plugins/enable", target(t2), 409)
	owner.do("admin/plugins/upgrade", target(t2), 409)
	in := target(t2)
	in["approveCapabilities"] = []string{"ui.slot"}
	owner.do("admin/plugins/upgrade", in, 200)
	user.do("admin/appearance", nil, 403)
	if len(user.do("appearance", nil, 200)["slots"].([]any)) != 3 ||
		len(owner.do("admin/appearance", nil, 200)["slots"].([]any)) != 2 {
		t.Fatal("slot audience")
	}
	owner.do("admin/plugins/grants", data{"pluginId": e2.ID, "version": e2.Version, "capabilities": []string{}}, 200)
	if len(user.do("appearance", nil, 200)["slots"].([]any)) != 0 {
		t.Fatal("slot grant not enforced")
	}
	owner.do("admin/plugins/grants", data{"pluginId": e2.ID, "version": e2.Version, "capabilities": []string{"ui.slot"}}, 200)
	scoped := target(t2)
	scoped["area"] = "admin"
	owner.do("admin/plugins/enable", scoped, 200)
	if user.do("appearance", nil, 200)["theme"] != nil || owner.do("admin/appearance", nil, 200)["theme"] == nil {
		t.Fatal("binding isolation")
	}
	e1.Revoked, e3.Revoked = true, true
	refresh(samples.SignedCatalog(priv, e1, e2, e3), 200)
	if owner.do("admin/plugins/upgrade", target(t1), 409)["error"] != "release_revoked" {
		t.Fatal("revoked upgrade target accepted")
	}
	refresh(samples.SignedCatalog(priv, samples.Entry(t1)), 409)
	if owner.do("admin/plugins/import", local(t3), 409)["error"] != "release_revoked" {
		t.Fatal("revoked ZIP imported")
	}
	installed := owner.do("admin/plugins", nil, 200)["plugins"].([]any)[0].(data)
	for _, v := range installed["versions"].([]any) {
		if v.(data)["version"] == "1.0.0" && v.(data)["revoked"] != true {
			t.Fatal("missing warning")
		}
	}
	owner.do(marketPath+"/config", data{"mode": "off"}, 200)
	owner.do("admin/plugins/import", local(t3), 409)
	owner.do("admin/plugins/disable", target(t2), 200)
	appearance := owner.do("admin/appearance", nil, 200)
	if appearance["theme"] != nil || len(appearance["slots"].([]any)) != 0 {
		t.Fatal("no builtin fallback")
	}
	owner.do("admin/plugins/enable", target(t1), 409)
	owner.do("admin/plugins/uninstall", target(t2), 200)
	requireSQL(t, db, "SELECT count(*)=0 FROM ds_panel.plugin_invocations")
	requireSQL(t, db, "SELECT count(*)=0 FROM ds_panel.theme_bindings WHERE plugin_id IS NOT NULL")
}

func TestDisconnectedMarketCommerce(t *testing.T) {
	owner, db := configuredSite(t, "demo", true)
	priv := registerThemeKey(owner)
	b := samples.ThemeBundle("1.0.0", priv)
	c := samples.SignedCatalog(priv, samples.Entry(b))
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected outbound request")
		}
		switch r.URL.Path {
		case "/catalog.json":
			json.NewEncoder(w).Encode(c)
		case "/packages/" + b.Envelope.PackageDigest + ".zip":
			w.Write(b.ZipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	owner.do("admin/plugins/endpoints", data{"id": "market", "name": "目录", "baseUrl": server.URL, "allowLocal": true}, 200)
	owner.do(marketPath+"/config", data{"mode": "remote", "catalogKey": "tide", "endpointId": "market"}, 200)
	owner.do(marketPath+"/refresh", data{}, 200)
	in := data{"id": b.Manifest.ID, "version": b.Manifest.Version, "publisher": b.Manifest.Publisher}
	review := owner.do(marketPath+"/review", in, 200)
	if review["packageBase64"] != b64(b.ZipBytes) || requests.Load() != 2 {
		t.Fatal("review failed")
	}
	requireSQL(t, db, "SELECT count(*)=0 FROM ds_panel.plugins")
	server.Close()
	owner.do(marketPath+"/refresh", data{}, 503)
	if len(owner.do(marketPath, nil, 200)["entries"].([]any)) != 1 {
		t.Fatal("unreachable market erased cache")
	}
	_, prod := setupMockProduct(owner, "immediate")
	for _, state := range []string{"unreachable", "off"} {
		if state == "off" {
			owner.do(marketPath+"/config", data{"mode": "off"}, 200)
		}
		buyer := owner.member(state)
		buyer.postKeyed(creditPath, "fund-"+state, topup("50000"), 200)
		order := buyAndPay(buyer, prod, state)
		drainAll(t, db, "demo")
		requireSQL(t, db, "SELECT count(*)=1 FROM services s WHERE s.origin_item_id='"+order["id"].(string)+"' AND s.status='active'")
		w := buyer.send("GET", "auth/session", nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), buyer.email) {
			t.Fatal("session unavailable")
		}
	}
}

func TestThreeAreaThemesAndOverrides(t *testing.T) {
	owner, db := installed(t)
	user := owner.member("portal-viewer")
	priv := registerThemeKey(owner)

	homePkg := samples.HomeThemeBundle(priv)
	portalPkg := samples.PortalThemeBundle(priv)
	adminPkg := samples.AdminThemeBundle(priv)
	importPkg := func(b samples.Bundle) {
		owner.do("admin/plugins/import", data{"packageBase64": b64(b.ZipBytes), "envelope": b.Envelope}, 200)
		owner.do("admin/plugins/grants", data{"pluginId": b.Manifest.ID, "version": b.Manifest.Version, "capabilities": []string{"ui.slot"}}, 200)
	}
	importPkg(homePkg)
	importPkg(portalPkg)
	importPkg(adminPkg)

	// Anonymous visitor can read home/appearance before any theme is bound.
	anon := &browser{t: t, h: owner.h}
	initialHome := anon.do("home/appearance", nil, 200)
	if initialHome["area"] != "home" || initialHome["theme"] != nil {
		t.Fatalf("unexpected default home appearance: %v", initialHome)
	}

	// Applying a theme to an unsupported area must fail with 422 theme_area_unsupported.
	badBind := owner.do("admin/themes/bind", data{"area": "admin", "pluginId": homePkg.Manifest.ID}, 422)
	if badBind["error"] != "theme_area_unsupported" {
		t.Fatalf("expected theme_area_unsupported, got %v", badBind)
	}
	badEnable := owner.do("admin/plugins/enable", data{"pluginId": portalPkg.Manifest.ID, "version": "1.0.0", "areas": []string{"home", "portal"}}, 422)
	if badEnable["error"] != "theme_area_unsupported" {
		t.Fatalf("expected theme_area_unsupported on enable, got %v", badEnable)
	}

	// Bind each of the three areas independently.
	owner.do("admin/themes/bind", data{"area": "home", "pluginId": homePkg.Manifest.ID}, 200)
	owner.do("admin/themes/bind", data{"area": "portal", "pluginId": portalPkg.Manifest.ID}, 200)
	res := owner.do("admin/themes/bind", data{"area": "admin", "pluginId": adminPkg.Manifest.ID}, 200)
	bindings := res["bindings"].(data)
	if bindings["home"] != homePkg.Manifest.ID || bindings["portal"] != portalPkg.Manifest.ID || bindings["admin"] != adminPkg.Manifest.ID {
		t.Fatalf("unexpected bindings: %v", bindings)
	}

	// Verify GET admin/themes exposes all three bindings and supportedAreas.
	themesResp := owner.do("admin/themes", nil, 200)
	if len(themesResp["themes"].([]any)) != 3 {
		t.Fatalf("expected 3 installed themes, got %v", themesResp["themes"])
	}

	// Verify each area endpoint returns only its own theme, declarative pages, and slots.
	homeApp := anon.do("home/appearance", nil, 200)
	homePages := homeApp["theme"].(data)["pages"].(data)["home"].(data)
	if homePages["variant"] != "stacked" || len(homeApp["slots"].([]any)) != 1 {
		t.Fatalf("home appearance mismatch: %v", homeApp)
	}

	portalApp := user.do("appearance", nil, 200)
	portalPages := portalApp["theme"].(data)["pages"].(data)["portal"].(data)
	if portalPages["dashboardVariant"] != "banner" || portalPages["navStyle"] != "compact-sidebar" || len(portalApp["slots"].([]any)) != 1 {
		t.Fatalf("portal appearance mismatch: %v", portalApp)
	}
	user.do("admin/appearance", nil, 403)

	adminApp := owner.do("admin/appearance", nil, 200)
	adminPages := adminApp["theme"].(data)["pages"].(data)["admin"].(data)
	if adminPages["shellVariant"] != "tinted" || adminPages["overviewVariant"] != "two-col" || len(adminApp["slots"].([]any)) != 1 {
		t.Fatalf("admin appearance mismatch: %v", adminApp)
	}

	// Restoring portal to builtin default must keep home and admin themes intact.
	owner.do("admin/themes/bind", data{"area": "portal", "pluginId": ""}, 200)
	if user.do("appearance", nil, 200)["theme"] != nil {
		t.Fatal("portal did not restore builtin default")
	}
	if anon.do("home/appearance", nil, 200)["theme"] == nil || owner.do("admin/appearance", nil, 200)["theme"] == nil {
		t.Fatal("restoring portal affected other areas")
	}

	// Disabling home theme clears only home binding; admin stays bound.
	owner.do("admin/plugins/disable", data{"pluginId": homePkg.Manifest.ID}, 200)
	if anon.do("home/appearance", nil, 200)["theme"] != nil {
		t.Fatal("disabled home theme still active")
	}
	if owner.do("admin/appearance", nil, 200)["theme"] == nil {
		t.Fatal("disabling home theme cleared admin theme")
	}
	requireSQL(t, db, "SELECT count(*)=1 FROM ds_panel.theme_bindings WHERE audience='admin' AND plugin_id='"+adminPkg.Manifest.ID+"'")
}
