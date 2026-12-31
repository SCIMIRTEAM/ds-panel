package extensions

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestThemeContract(t *testing.T) {
	raw, err := os.ReadFile("../../extensions/samples/theme.json")
	if err != nil {
		t.Fatal(err)
	}
	theme, err := ValidateTheme(raw)
	if err != nil {
		t.Fatal(err)
	}
	normalized, _ := json.Marshal(theme)
	if _, err = ValidateTheme(normalized); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"#abc", "#aBce", "#123aAf", "#12345600", "rgb(4 15 26 / 30%)", "hsl(120,50%,50%)", "rgba(0,0,0,.1)"} {
		if _, err := parsePaint(s); err != nil {
			t.Errorf("valid color %q", s)
		}
	}
	for _, v := range []string{
		"#FF514B", " #fF514b00 ", "rgb(255, 81, 75)", "rgba(255,81,75,.01)", "rgb(255\t81 75 / 0)",
		"RGB(100% 31.7647% 29.41176% / 0%)", "hsl(2 100% 64.705882%)", "hsla(362,100%,64.706%,0.2)",
		"hsl(2deg 100% 64.705882%)", "var(--danger)", "rgb(calc(200 + 55) 81 75)", "javascript:alert(1)", "url(https://example.invalid)",
		"expression(1)", "@import 'file'", "<script>", "<svg onload='alert(1)'/>", "red;display:none", "#12345", "#1234567",
	} {
		for _, key := range []string{"chart-bar", "shadow", "fill", "stroke"} {
			var x map[string]map[string]any
			json.Unmarshal(raw, &x)
			target := "dark"
			if key == "fill" || key == "stroke" {
				target = "mark"
			}
			x[target][key] = v
			b, _ := json.Marshal(x)
			if _, err := ValidateTheme(b); err == nil {
				t.Errorf("accepted %s=%q", key, v)
			}
		}
	}
	for _, fn := range []func(map[string]map[string]any){
		func(x map[string]map[string]any) { delete(x, "light") },
		func(x map[string]map[string]any) { delete(x["dark"], "text-muted") },
		func(x map[string]map[string]any) { x["dark"]["text-primary"] = x["dark"]["surface"] },
		func(x map[string]map[string]any) { x["layout"]["space-md"] = 64 },
		func(x map[string]map[string]any) { x["layout"]["radius-card"] = -1 },
		func(x map[string]map[string]any) { x["layout"]["z-index"] = 2 },
		func(x map[string]map[string]any) { x["mark"]["path"] = "M0 0<script>" },
		func(x map[string]map[string]any) { x["overrides"] = map[string]any{"script": "alert(1)"} },
	} {
		var x map[string]map[string]any
		json.Unmarshal(raw, &x)
		fn(x)
		b, _ := json.Marshal(x)
		if _, err := ValidateTheme(b); err == nil {
			t.Fatal("accepted invalid theme")
		}
	}
	if _, err := ValidateTheme([]byte(strings.Replace(string(raw), "{", `{"light":{},`, 1))); err == nil {
		t.Fatal("duplicate key")
	}
}

func TestSlotAllowlist(t *testing.T) {
	s := ManifestSlot{Slot: AllowedSlots[0], View: "link", Label: "账单", Href: "/orders"}
	if !s.valid() {
		t.Fatal("local link rejected")
	}
	for _, v := range []string{"javascript:alert(1)", "//example.invalid", "/admin/plugins", "/orders#bad", "/api/v1/auth/logout"} {
		s.Href = v
		if s.valid() {
			t.Fatal("unsafe link", v)
		}
	}
	for _, label := range []string{"<img onerror=alert(1)>", "javascript:alert(1)", "@import", "expression(0)"} {
		if (ManifestSlot{Slot: AllowedSlots[1], View: "badge", Label: label}).valid() {
			t.Fatal("unsafe label")
		}
	}
	if (ManifestSlot{Slot: AllowedSlots[2], View: "action", Label: "按钮", Action: "eval"}).valid() {
		t.Fatal("unsafe action")
	}
	if !(ManifestSlot{Slot: "home.access.footer", View: "card", Label: "服务承诺", Value: "全天候在线支持"}).valid() {
		t.Fatal("valid home slot rejected")
	}
	if (ManifestSlot{Slot: "home.access.footer", View: "link", Label: "钱包", Href: "/wallet"}).valid() {
		t.Fatal("private portal link allowed on home slot")
	}
}

func TestThemeAreasAndDeclarativePages(t *testing.T) {
	raw, err := os.ReadFile("../../extensions/samples/theme.json")
	if err != nil {
		t.Fatal(err)
	}
	var base map[string]any
	if err := json.Unmarshal(raw, &base); err != nil {
		t.Fatal(err)
	}
	full := map[string]any{
		"areas":  []string{"admin", "home", "portal"},
		"light":  base["light"],
		"dark":   base["dark"],
		"layout": base["layout"],
		"mark":   base["mark"],
		"pages": map[string]any{
			"home": map[string]any{
				"variant":           "stacked",
				"headline":          "极光门户",
				"subtitle":          "高可用云服务入口",
				"formTitle":         "账号登录",
				"notice":            "欢迎使用极光门户",
				"showGlobe":         false,
				"showStatus":        true,
				"showAnnouncements": true,
				"sections":          []string{"notice", "access", "highlights", "announcements"},
				"highlights": []map[string]any{
					{"title": "多区节点", "description": "稳定接入核心机房", "icon": "globe"},
				},
			},
			"portal": map[string]any{
				"dashboardVariant":  "banner",
				"navStyle":          "compact-sidebar",
				"welcomeTitle":      "星云工作台",
				"welcomeSubtitle":   "查看服务器与订单状态",
				"notice":            "支持快捷续费",
				"showGlobe":         false,
				"showStatus":        true,
				"showAnnouncements": true,
				"showSecurity":      true,
				"sections":          []string{"hero", "announcements", "status"},
				"quickLinks": []map[string]any{
					{"label": "商城", "href": "/shop", "icon": "shop"},
				},
			},
			"admin": map[string]any{
				"shellVariant":    "tinted",
				"overviewVariant": "two-col",
				"headerBadge":     "青瓷运维",
				"bannerTitle":     "运营总控台",
				"bannerSubtitle":  "关注待处置操作与工单",
				"notice":          "定期核对账本",
				"showHero":        true,
				"showBadges":      false,
				"sections":        []string{"operations", "tickets", "orders"},
			},
		},
	}
	encoded, _ := json.Marshal(full)
	parsed, err := ValidateTheme(encoded)
	if err != nil {
		t.Fatalf("valid declarative theme rejected: %v", err)
	}
	if len(parsed.Areas) != 3 || parsed.Areas[0] != "home" || parsed.Areas[1] != "portal" || parsed.Areas[2] != "admin" {
		t.Fatalf("areas not normalized: %v", parsed.Areas)
	}
	roundTrip, _ := json.Marshal(parsed)
	if _, err := ValidateTheme(roundTrip); err != nil {
		t.Fatalf("round-trip failed: %v", err)
	}

	clone := func() map[string]any {
		var m map[string]any
		_ = json.Unmarshal(encoded, &m)
		return m
	}
	badCases := []struct {
		name string
		edit func(map[string]any)
	}{
		{"empty areas", func(m map[string]any) { m["areas"] = []string{} }},
		{"unknown area", func(m map[string]any) { m["areas"] = []string{"home", "other"} }},
		{"duplicate area", func(m map[string]any) { m["areas"] = []string{"home", "home"} }},
		{"null areas", func(m map[string]any) { m["areas"] = nil }},
		{"pages outside declared areas", func(m map[string]any) { m["areas"] = []string{"home"} }},
		{"unknown home variant", func(m map[string]any) { m["pages"].(map[string]any)["home"].(map[string]any)["variant"] = "custom" }},
		{"home missing access section", func(m map[string]any) { m["pages"].(map[string]any)["home"].(map[string]any)["sections"] = []string{"notice", "announcements"} }},
		{"home duplicate section", func(m map[string]any) { m["pages"].(map[string]any)["home"].(map[string]any)["sections"] = []string{"access", "access"} }},
		{"home html headline", func(m map[string]any) { m["pages"].(map[string]any)["home"].(map[string]any)["headline"] = "<script>alert(1)</script>" }},
		{"home css url notice", func(m map[string]any) { m["pages"].(map[string]any)["home"].(map[string]any)["notice"] = "url(https://evil.invalid)" }},
		{"home unknown field", func(m map[string]any) { m["pages"].(map[string]any)["home"].(map[string]any)["css"] = "body{color:red}" }},
		{"home null showGlobe", func(m map[string]any) { m["pages"].(map[string]any)["home"].(map[string]any)["showGlobe"] = nil }},
		{"home too many highlights", func(m map[string]any) {
			m["pages"].(map[string]any)["home"].(map[string]any)["highlights"] = []map[string]any{
				{"title": "一", "description": "说明一"},
				{"title": "二", "description": "说明二"},
				{"title": "三", "description": "说明三"},
				{"title": "四", "description": "说明四"},
			}
		}},
		{"portal bad href", func(m map[string]any) {
			m["pages"].(map[string]any)["portal"].(map[string]any)["quickLinks"] = []map[string]any{
				{"label": "后台", "href": "/admin/plugins"},
			}
		}},
		{"portal bad icon", func(m map[string]any) {
			m["pages"].(map[string]any)["portal"].(map[string]any)["quickLinks"] = []map[string]any{
				{"label": "商城", "href": "/shop", "icon": "evil-svg"},
			}
		}},
		{"admin bad shellVariant", func(m map[string]any) { m["pages"].(map[string]any)["admin"].(map[string]any)["shellVariant"] = "floating" }},
		{"admin overlong headerBadge", func(m map[string]any) { m["pages"].(map[string]any)["admin"].(map[string]any)["headerBadge"] = strings.Repeat("徽", 21) }},
		{"admin bad section", func(m map[string]any) { m["pages"].(map[string]any)["admin"].(map[string]any)["sections"] = []string{"unknown"} }},
	}
	for _, tc := range badCases {
		m := clone()
		tc.edit(m)
		b, _ := json.Marshal(m)
		if _, err := ValidateTheme(b); err == nil {
			t.Errorf("accepted invalid theme case: %s", tc.name)
		}
	}

	// Verify manifest areas validation and manifest/theme mismatch rejection.
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(id string) (TrustedKey, bool, error) {
		return TrustedKey{KeyID: id, Publisher: "Example", PublicKey: pub, Status: "active"}, true, nil
	}
	checkPkg := func(m Manifest, themeRaw []byte) error {
		mb, _ := json.Marshal(m)
		z := buildZip(t, map[string][]byte{"manifest.json": mb, "theme.json": themeRaw})
		env := SignPackage(z, m, "local", key)
		_, err := InspectPackage(z, &env, "production", lookup)
		return err
	}
	m := Manifest{ManifestVersion: 1, ID: "org.example.home", Name: "首页主题", Version: "1.0.0", Core: "^1.0.0", API: "^1.0.0", Kind: "theme", Entry: "theme.json", Areas: []string{"home"}, Publisher: "Example", License: "Apache-2.0"}
	if err := checkPkg(m, raw); err != nil {
		t.Fatalf("manifest-only areas rejected: %v", err)
	}
	mMismatch := m
	mMismatch.Areas = []string{"admin"}
	homeOnly := clone()
	homeOnly["areas"] = []string{"home"}
	delete(homeOnly["pages"].(map[string]any), "portal")
	delete(homeOnly["pages"].(map[string]any), "admin")
	homeOnlyRaw, _ := json.Marshal(homeOnly)
	if checkPkg(mMismatch, homeOnlyRaw) == nil {
		t.Fatal("accepted mismatched manifest.areas and theme.areas")
	}
	nonTheme := m
	nonTheme.Kind = "extension"
	nonTheme.Entry = "module.wasm"
	mb, _ := json.Marshal(nonTheme)
	if _, err := ParseManifest(mb); err == nil {
		t.Fatal("accepted areas on non-theme manifest")
	}
}

func TestSignedThemePackageBoundary(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../extensions/samples/theme.json")
	if err != nil {
		t.Fatal(err)
	}
	manifest := Manifest{ManifestVersion: 1, ID: "org.example.theme", Name: "Theme", Version: "1.0.0", Core: "^1.0.0", API: "^1.0.0", Kind: "theme", Entry: "theme.json", Publisher: "Example", License: "Apache-2.0"}
	lookup := func(id string) (TrustedKey, bool, error) {
		return TrustedKey{KeyID: id, Publisher: "Example", PublicKey: pub, Status: "active"}, true, nil
	}
	inspect := func(m Manifest, theme []byte, extra string) error {
		encoded, _ := json.Marshal(m)
		files := map[string][]byte{"manifest.json": encoded, "theme.json": theme}
		if extra != "" {
			files[extra] = []byte("<script>")
		}
		z := buildZip(t, files)
		envelope := SignPackage(z, m, "local", key)
		_, err := InspectPackage(z, &envelope, "production", lookup)
		return err
	}
	if err := inspect(manifest, raw, ""); err != nil {
		t.Fatal(err)
	}
	if inspect(manifest, raw, "logo.svg") == nil || inspect(manifest, raw, "module.wasm") == nil || inspect(manifest, []byte(`{"light":{},"dark":{}}`), "") == nil {
		t.Fatal("unsafe theme accepted")
	}
	manifest.Hooks = []ManifestHook{{Name: "order.beforeCreate", Handler: "run"}}
	if inspect(manifest, raw, "") == nil {
		t.Fatal("executable theme accepted")
	}
	manifest.Hooks = nil
	manifest.Capabilities = []string{"ui.slot"}
	manifest.Slots = []ManifestSlot{{Slot: "portal.dashboard.cards", View: "link", Label: "查看", Href: "javascript:alert(1)"}}
	if inspect(manifest, raw, "") == nil {
		t.Fatal("unsafe slot accepted")
	}
}

func TestCatalogOrderingAndShape(t *testing.T) {
	versions := []string{"1.0.0-rc.2", "1.0.0-rc.10", "1.0.0", "1.2.0", "1.10.0"}
	var prev Semver
	for _, v := range versions {
		next, err := ParseSemver(v)
		if err != nil || CompareSemver(next, prev) <= 0 {
			t.Fatal(v)
		}
		prev = next
	}
	for _, raw := range []string{`{"keyId":"abc","entries":[],"entries":[],"signature":"abc"}`, `{"keyId":"abc","entries":null,"signature":"abc"}`, `{"keyId":"abc","entries":[{}],"signature":"abc"}`} {
		if _, err := parseCatalog([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
