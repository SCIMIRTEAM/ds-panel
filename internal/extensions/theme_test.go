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
