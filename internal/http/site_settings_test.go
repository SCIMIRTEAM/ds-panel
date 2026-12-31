package httpapi

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ds-panel/internal/backup"
	"ds-panel/internal/domains/acmetest"
	"ds-panel/internal/install"
	"ds-panel/internal/site"
	"ds-panel/internal/testpg"
)

func testPNGBytes(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 12, 12))
	for y := range 12 {
		for x := range 12 {
			img.Set(x, y, color.NRGBA{R: r, G: g, B: b, A: 0xFF})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testJPEGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for y := range 12 {
		for x := range 12 {
			img.Set(x, y, color.RGBA{R: 0x4C, G: 0x8C, B: 0xE0, A: 0xFF})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testWebPBytes() []byte {
	var payload [8]byte
	payload[0] = 0x2f
	bits := uint32(15) | (uint32(15) << 14)
	binary.LittleEndian.PutUint32(payload[1:5], bits)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString("VP8L")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload[:])
	return buf.Bytes()
}

func (b *browser) uploadSiteAsset(kind, filename string, content []byte, withCSRF bool) *httptest.ResponseRecorder {
	b.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		b.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		b.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, origin+"/api/v1/admin/site-settings/assets/"+kind, &body)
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

func setupSiteSettingsFixture(t *testing.T, installName, currency, tz string) (*browser, *sql.DB, install.Store, *testpg.Fixture) {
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

	private := func(value string) string {
		path := filepath.Join(t.TempDir(), "credential")
		if os.WriteFile(path, []byte(value), 0600) != nil {
			t.Fatal("fixture")
		}
		return path
	}

	c := config(t)
	c.Database = install.Database{
		Address: pg.Address, Name: pg.Name, User: pg.Migration, RuntimeUser: pg.Runtime,
		PasswordFile: private(pg.MigrationPassword), RuntimePasswordFile: private(pg.RuntimePassword),
	}
	code, err := c.Gate.Store.Init(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, csrf, err := c.Gate.Claim(code)
	if err != nil {
		t.Fatal(err)
	}
	f := install.Flow{Gate: c.Gate, Bundled: c.Database, Origin: origin, Domains: acmetest.NewInstallManager(t)}
	ref, err := f.CheckDatabase(t.Context(), s, csrf, install.DatabaseInput{Kind: "bundled"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.BindDomain(t.Context(), s, csrf, ref, acmetest.Host); err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, email: "owner@example.invalid", password: rand.Text() + "#a8B"}
	review, err := f.Prepare(t.Context(), s, csrf, ref, install.SiteInput{
		Settings: install.Settings{
			Domain: acmetest.Host, Name: installName, Mode: "demo",
			Currency: currency, Origin: origin, Timezone: tz,
		},
		Email: b.email, Password: b.password, Confirm: b.password,
	})
	if err != nil {
		t.Fatalf("install prepare failed: %v", err)
	}
	if err := f.Submit(t.Context(), s, csrf, review.RequestID); err != nil {
		t.Fatalf("install submit failed: %v", err)
	}
	b.h = New(c)
	b.login()
	b.fresh()
	b.do("admin/registration", data{"enabled": true}, 200)
	return b, pg.DB, c.Gate.Store, pg
}

func TestPreInstallPublicSiteDefaultsAndAccessControl(t *testing.T) {
	c := config(t)
	h := New(c)

	// Before init: canonical loopback can fetch defaults; remote direct-IP is closed (403).
	w := call(h, local("GET", "/api/v1/site", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for pre-install GET /api/v1/site, got %d: %s", w.Code, w.Body.String())
	}
	var got site.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "DS-Panel" || got.Language != "zh-CN" || got.Timezone != "Asia/Shanghai" || got.Currency != "CNY" || got.CurrencySymbol != "¥" || got.Revision != 1 {
		t.Fatalf("unexpected pre-install defaults: %+v", got)
	}
	if call(h, remoteInstallRequest("GET", "/api/v1/site", "")).Code != http.StatusForbidden {
		t.Fatal("remote direct-IP /api/v1/site allowed before init")
	}

	// After init (wizard active): direct-IP wizard may read /api/v1/site, still blocks /api/v1/admin/*.
	if _, err := c.Gate.Store.Init(time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := call(h, remoteInstallRequest("GET", "/api/v1/site", "")); w.Code != http.StatusOK {
		t.Fatalf("remote wizard GET /api/v1/site failed: %d", w.Code)
	}
	if w := call(h, remoteInstallRequest("GET", "/api/v1/admin/site-settings", "")); w.Code != http.StatusForbidden {
		t.Fatalf("remote wizard must not access admin settings: %d", w.Code)
	}
	if w := call(h, local("GET", "/api/v1/site?extra=1", "")); w.Code != http.StatusBadRequest {
		t.Fatalf("unexpected query param accepted: %d", w.Code)
	}
}

func TestInstallWizardBlankNameDefaultsToDSPanel(t *testing.T) {
	owner, _, _, _ := setupSiteSettingsFixture(t, "   ", "USD", "America/New_York")

	// Public GET /api/v1/site returns DS-Panel with USD/$ and installed timezone.
	w := call(owner.h, local("GET", "/api/v1/site", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/site failed: %d %s", w.Code, w.Body.String())
	}
	var got site.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "DS-Panel" || got.Currency != "USD" || got.CurrencySymbol != "$" || got.Timezone != "America/New_York" || got.Revision != 1 {
		t.Fatalf("unexpected blank-name installed settings: %+v", got)
	}
}

func TestSiteSettingsRBACCSRFUpdateAssetsMailHTMLAndBackup(t *testing.T) {
	owner, db, store, pg := setupSiteSettingsFixture(t, "InitialBrand", "CNY", "Asia/Shanghai")
	ctx := t.Context()

	// 1. Default installed values & public JSON contract (all string fields present, no sensitive fields).
	pubW := call(owner.h, local("GET", "/api/v1/site", ""))
	if pubW.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/site expected 200, got %d", pubW.Code)
	}
	var pubRaw map[string]any
	if err := json.Unmarshal(pubW.Body.Bytes(), &pubRaw); err != nil {
		t.Fatal(err)
	}
	expectedKeys := []string{
		"name", "subtitle", "description", "logoLight", "logoDark", "favicon",
		"footer", "icp", "contactEmail", "contactQQ", "contactTelegram", "contactPhone",
		"seoTitle", "seoDescription", "seoKeywords", "language", "timezone",
		"currency", "currencySymbol", "revision",
	}
	if len(pubRaw) != len(expectedKeys) {
		t.Fatalf("unexpected public Settings key count %d (want %d): %+v", len(pubRaw), len(expectedKeys), pubRaw)
	}
	for _, k := range expectedKeys {
		if _, ok := pubRaw[k]; !ok {
			t.Fatalf("missing key %q in public Settings response", k)
		}
	}
	if pubRaw["name"] != "InitialBrand" || pubRaw["currency"] != "CNY" || pubRaw["currencySymbol"] != "¥" {
		t.Fatalf("unexpected initial Settings: %+v", pubRaw)
	}

	// 2. Unauthenticated and non-admin roles denied (401 / 403), admin & owner allowed.
	if w := call(owner.h, local("GET", "/api/v1/admin/site-settings", "")); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET admin/site-settings expected 401, got %d", w.Code)
	}
	if w := call(owner.h, local("GET", "/api/v1/admin/site-settings/mail-preview?template=welcome", "")); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET mail-preview expected 401, got %d", w.Code)
	}
	anonSession := &browser{t: t, h: owner.h}
	anonSession.do("auth/session", nil, 200)
	anonSession.doMethod("PUT", "admin/site-settings", data{"name": "Hack", "timezone": "UTC"}, 401)
	if w := anonSession.uploadSiteAsset("logo-light", "a.png", testPNGBytes(t, 1, 2, 3), true); w.Code != 401 {
		t.Fatalf("unauthenticated asset upload expected 401, got %d", w.Code)
	}
	anonSession.doMethod("DELETE", "admin/site-settings/assets/logo-light", nil, 401)

	regular := owner.member("site-user")
	support := owner.member("site-support")
	finance := owner.member("site-finance")
	ops := owner.member("site-ops")
	admin := owner.member("site-admin")
	owner.do("admin/users/roles", data{"id": support.id, "roles": []string{"support"}}, 200)
	owner.do("admin/users/roles", data{"id": finance.id, "roles": []string{"finance"}}, 200)
	owner.do("admin/users/roles", data{"id": ops.id, "roles": []string{"operations"}}, 200)
	owner.do("admin/users/roles", data{"id": admin.id, "roles": []string{"admin"}}, 200)
	for _, b := range []*browser{support, finance, ops, admin} {
		*b = *b.another()
		b.login()
	}

	for roleName, actor := range map[string]*browser{
		"user": regular, "support": support, "finance": finance, "operations": ops,
	} {
		actor.doMethod("GET", "admin/site-settings", nil, 403)
		actor.doMethod("PUT", "admin/site-settings", data{"name": "Denied", "timezone": "UTC"}, 403)
		if w := actor.uploadSiteAsset("logo-light", "x.png", testPNGBytes(t, 1, 2, 3), true); w.Code != 403 {
			t.Fatalf("role %s asset upload expected 403, got %d", roleName, w.Code)
		}
		actor.doMethod("DELETE", "admin/site-settings/assets/logo-light", nil, 403)
		actor.doMethod("GET", "admin/site-settings/mail-preview?template=welcome", nil, 403)
		pageReq := local("GET", "/admin/settings", "")
		pageReq.AddCookie(actor.cookie)
		if w := call(owner.h, pageReq); w.Code != 403 {
			t.Fatalf("role %s should not access /admin/settings page: %d", roleName, w.Code)
		}
	}

	// Admin CAN access /admin/settings page and GET /api/v1/admin/site-settings.
	adminPage := local("GET", "/admin/settings", "")
	adminPage.AddCookie(admin.cookie)
	if w := call(owner.h, adminPage); w.Code != 200 {
		t.Fatalf("admin should access /admin/settings, got %d", w.Code)
	}
	adminGot := admin.doMethod("GET", "admin/site-settings", nil, 200)
	if adminGot["name"] != "InitialBrand" {
		t.Fatalf("admin GET site-settings mismatch: %+v", adminGot)
	}

	// 3. CSRF enforcement on PUT, POST asset, DELETE asset.
	noCSRF := *admin
	noCSRF.csrf = "wrong-token"
	noCSRF.doMethod("PUT", "admin/site-settings", data{"name": "NoCSRF", "timezone": "UTC"}, 403)
	if w := admin.uploadSiteAsset("logo-light", "logo.png", testPNGBytes(t, 1, 2, 3), false); w.Code != 403 {
		t.Fatalf("POST asset without CSRF expected 403, got %d", w.Code)
	}
	noCSRF.doMethod("DELETE", "admin/site-settings/assets/logo-light", nil, 403)

	// 4. PUT /api/v1/admin/site-settings: full update, currency immutable, optimistic lock 409, empty currencySymbol fallback.
	upd := admin.doMethod("PUT", "admin/site-settings", data{
		"name":            `Nebula <Cloud>`,
		"subtitle":        "新一代云面板",
		"description":     "稳定高效的云资源控制台",
		"footer":          "© 2026 Nebula",
		"icp":             "京ICP备20260001号",
		"contactEmail":    "Ops@Nebula.Invalid",
		"contactQQ":       "900001",
		"contactTelegram": "@nebula_help",
		"contactPhone":    "400-800-9000",
		"seoTitle":        `Nebula "SEO" & <Title>`,
		"seoDescription":  `Fast & <Reliable> Cloud`,
		"seoKeywords":     "cloud, vps, nebula",
		"language":        "zh-TW",
		"timezone":        "Asia/Tokyo",
		"currency":        "USD", // must NOT alter settlement currency!
		"currencySymbol":  "CN¥",
		"revision":        1,
	}, 200)
	if upd["name"] != `Nebula <Cloud>` || upd["currency"] != "CNY" || upd["currencySymbol"] != "CN¥" ||
		upd["contactEmail"] != "ops@nebula.invalid" || upd["language"] != "zh-TW" || upd["timezone"] != "Asia/Tokyo" ||
		upd["revision"].(float64) != 2 {
		t.Fatalf("unexpected PUT response: %+v", upd)
	}

	// Stale revision -> 409 conflict
	admin.doMethod("PUT", "admin/site-settings", data{
		"name": "Stale", "timezone": "UTC", "revision": 1,
	}, 409)

	// Blank currencySymbol falls back to default symbol for CNY ("¥").
	updBlankSym := admin.doMethod("PUT", "admin/site-settings", data{
		"name":            `Nebula <Cloud>`,
		"subtitle":        "新一代云面板",
		"description":     "稳定高效的云资源控制台",
		"footer":          "© 2026 Nebula",
		"icp":             "京ICP备20260001号",
		"contactEmail":    "ops@nebula.invalid",
		"contactQQ":       "900001",
		"contactTelegram": "@nebula_help",
		"contactPhone":    "400-800-9000",
		"seoTitle":        `Nebula "SEO" & <Title>`,
		"seoDescription":  `Fast & <Reliable> Cloud`,
		"seoKeywords":     "cloud, vps, nebula",
		"language":        "zh-TW",
		"timezone":        "Asia/Tokyo",
		"currencySymbol":  "",
		"revision":        2,
	}, 200)
	if updBlankSym["currencySymbol"] != "¥" || updBlankSym["revision"].(float64) != 3 {
		t.Fatalf("empty currencySymbol did not fall back to ¥: %+v", updBlankSym)
	}

	// /api/v1/auth/session reflects updated site name and timezone immediately.
	sess := admin.do("auth/session", nil, 200)
	if sess["site"] != `Nebula <Cloud>` || sess["timezone"] != "Asia/Tokyo" {
		t.Fatalf("auth/session did not reflect live site settings: %+v", sess)
	}

	// 5. Asset uploads: PNG, JPEG, WebP, SVG; verify headers, versioned URL, replacement cleanup, oversized & malicious SVG rejection.
	png1 := testPNGBytes(t, 0x33, 0x6A, 0xB5)
	wPNG := admin.uploadSiteAsset("logo-light", "../../evil.png", png1, true)
	if wPNG.Code != 200 {
		t.Fatalf("PNG upload failed: %d %s", wPNG.Code, wPNG.Body.String())
	}
	var afterPNG site.Settings
	if err := json.Unmarshal(wPNG.Body.Bytes(), &afterPNG); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(afterPNG.LogoLight, "/site-assets/logo-light?v=") || strings.Contains(afterPNG.LogoLight, "evil") {
		t.Fatalf("bad server-generated asset URL: %q", afterPNG.LogoLight)
	}
	// Fetch public asset without login (including cross-site image fetch for mail clients!)
	getAsset := httptest.NewRequest("GET", origin+afterPNG.LogoLight, nil)
	getAsset.RemoteAddr = "127.0.0.1:52500"
	getAsset.Header.Set("Sec-Fetch-Site", "cross-site")
	getAsset.Header.Set("Sec-Fetch-Dest", "image")
	assetResp := call(owner.h, getAsset)
	if assetResp.Code != 200 || !bytes.Equal(assetResp.Body.Bytes(), png1) {
		t.Fatalf("GET site-asset PNG failed: %d len=%d", assetResp.Code, assetResp.Body.Len())
	}
	if assetResp.Header().Get("Content-Type") != "image/png" ||
		assetResp.Header().Get("X-Content-Type-Options") != "nosniff" ||
		assetResp.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		!strings.Contains(assetResp.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("bad site-asset headers: %+v", assetResp.Header())
	}

	// Capture old storage key on disk before replacing logo-light with JPEG, verify old blob is cleaned up.
	var oldKey string
	if err := db.QueryRowContext(ctx, "SELECT logo_light_key FROM ds_panel.site_profile WHERE singleton").Scan(&oldKey); err != nil || oldKey == "" {
		t.Fatalf("expected logo_light_key in DB: %v", err)
	}

	jpgBytes := testJPEGBytes(t)
	wJPG := admin.uploadSiteAsset("logo-light", "brand.jpg", jpgBytes, true)
	if wJPG.Code != 200 {
		t.Fatalf("JPEG replacement failed: %d %s", wJPG.Code, wJPG.Body.String())
	}
	var afterJPG site.Settings
	_ = json.Unmarshal(wJPG.Body.Bytes(), &afterJPG)
	if afterJPG.LogoLight == afterPNG.LogoLight {
		t.Fatal("replacement did not change asset version parameter")
	}
	if _, err := os.Stat(filepath.Join(store.Data, "site-assets", oldKey)); !os.IsNotExist(err) {
		t.Fatal("replaced old asset file was not cleaned up")
	}
	jpgResp := call(owner.h, local("GET", afterJPG.LogoLight, ""))
	if jpgResp.Code != 200 || jpgResp.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(jpgResp.Body.Bytes(), jpgBytes) {
		t.Fatalf("replaced JPEG serve failed: %d ct=%s", jpgResp.Code, jpgResp.Header().Get("Content-Type"))
	}

	// Upload WebP to logo-dark
	webpBytes := testWebPBytes()
	wWebP := admin.uploadSiteAsset("logo-dark", "dark.webp", webpBytes, true)
	if wWebP.Code != 200 {
		t.Fatalf("WebP upload failed: %d %s", wWebP.Code, wWebP.Body.String())
	}
	var afterWebP site.Settings
	_ = json.Unmarshal(wWebP.Body.Bytes(), &afterWebP)
	webpResp := call(owner.h, local("GET", afterWebP.LogoDark, ""))
	if webpResp.Code != 200 || webpResp.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("WebP serve failed: %d ct=%s", webpResp.Code, webpResp.Header().Get("Content-Type"))
	}

	// Upload clean SVG to favicon
	cleanSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><style>.a{fill:#000}</style><circle cx="16" cy="16" r="14" fill="#336AB5"/></svg>`)
	wSVG := admin.uploadSiteAsset("favicon", "icon.svg", cleanSVG, true)
	if wSVG.Code != 200 {
		t.Fatalf("SVG upload failed: %d %s", wSVG.Code, wSVG.Body.String())
	}
	var afterSVG site.Settings
	_ = json.Unmarshal(wSVG.Body.Bytes(), &afterSVG)
	svgResp := call(owner.h, local("GET", afterSVG.Favicon, ""))
	if svgResp.Code != 200 || svgResp.Header().Get("Content-Type") != "image/svg+xml" ||
		svgResp.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		strings.Contains(svgResp.Body.String(), "<style") {
		t.Fatalf("sanitized SVG serve failed: %d ct=%s body=%s", svgResp.Code, svgResp.Header().Get("Content-Type"), svgResp.Body.String())
	}

	// Oversized file (> 2 MiB) -> 413; current logo-light MUST remain intact!
	tooBig := bytes.Repeat([]byte{'X'}, site.MaxAssetBytes+1)
	if w := admin.uploadSiteAsset("logo-light", "huge.png", tooBig, true); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload expected 413, got %d: %s", w.Code, w.Body.String())
	}
	// Spoofed extension / fake PNG -> 422
	if w := admin.uploadSiteAsset("logo-light", "fake.png", []byte("<html>not png</html>"), true); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("fake png expected 422, got %d", w.Code)
	}
	// Malicious SVGs -> 422; current asset remains untouched!
	for name, badSVG := range map[string]string{
		"script":        `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"onload":        `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`,
		"foreignObject": `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject></svg>`,
		"doctype":       `<!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg"><text>&x;</text></svg>`,
		"external_ref":  `<svg xmlns="http://www.w3.org/2000/svg"><use href="https://evil.invalid/a.svg#x"/></svg>`,
		"bad_css":       `<svg xmlns="http://www.w3.org/2000/svg"><style>@import url(https://evil.invalid/a.css);</style></svg>`,
	} {
		if w := admin.uploadSiteAsset("favicon", name+".svg", []byte(badSVG), true); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("malicious SVG %s expected 422, got %d: %s", name, w.Code, w.Body.String())
		}
	}
	// Verify current favicon & logo-light were NOT lost after failed uploads!
	if w := call(owner.h, local("GET", afterJPG.LogoLight, "")); w.Code != 200 {
		t.Fatalf("logo-light lost after failed uploads: %d", w.Code)
	}
	if w := call(owner.h, local("GET", afterSVG.Favicon, "")); w.Code != 200 {
		t.Fatalf("favicon lost after failed uploads: %d", w.Code)
	}

	// 6. Server-side HTML injection (title, SEO meta, lang, favicon) on public /login and authed /home.
	loginPage := call(owner.h, local("GET", "/login", ""))
	if loginPage.Code != 200 {
		t.Fatalf("GET /login failed: %d", loginPage.Code)
	}
	htmlBody := loginPage.Body.String()
	for _, want := range []string{
		`lang="zh-TW"`,
		`<title>Nebula &#34;SEO&#34; &amp; &lt;Title&gt;</title>`,
		`<meta name="description" content="Fast &amp; &lt;Reliable&gt; Cloud" />`,
		`<meta name="keywords" content="cloud, vps, nebula" />`,
		`<link rel="icon" href="` + afterSVG.Favicon + `" />`,
	} {
		if !strings.Contains(htmlBody, want) {
			t.Fatalf("HTML injection missing %q in:\n%s", want, htmlBody)
		}
	}
	if strings.Contains(htmlBody, "<Title>") || strings.Contains(htmlBody, "<Reliable>") {
		t.Fatalf("unescaped angle brackets leaked into HTML:\n%s", htmlBody)
	}

	// 7. Mail preview endpoint
	for _, tpl := range []string{"welcome", "password_reset", "order_notice"} {
		prev := admin.doMethod("GET", "admin/site-settings/mail-preview?template="+tpl, nil, 200)
		subj, _ := prev["subject"].(string)
		textBody, _ := prev["text"].(string)
		htmlMail, _ := prev["html"].(string)
		if !strings.Contains(subj, `Nebula <Cloud>`) ||
			!strings.Contains(textBody, "Asia/Tokyo") ||
			!strings.Contains(htmlMail, afterJPG.LogoLight) ||
			!strings.Contains(htmlMail, "Nebula &lt;Cloud&gt;") {
			t.Fatalf("unexpected mail preview for %s: subj=%q", tpl, subj)
		}
	}
	admin.doMethod("GET", "admin/site-settings/mail-preview?template=invalid", nil, 422)

	// 8. Backup & Restore preserves site_profile AND site-assets files!
	bakPath := filepath.Join(t.TempDir(), "site.dsbak")
	_, err := backup.Create(ctx, backup.BackupOptions{
		DataDir: store.Data, RootKeyFile: store.KeyFile, OutPath: bakPath,
		AllowUnencrypted: true,
		DB: backup.DBTarget{
			Address: pg.Address, Name: pg.Name, Schema: "ds_panel",
			User: pg.Migration, Password: pg.MigrationPassword, RuntimeUser: pg.Runtime, TLS: "disable",
		},
	})
	if err != nil {
		t.Fatalf("backup.Create failed: %v", err)
	}
	tgtPG, err := testpg.Open(os.Getenv("DS_TEST_PG_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer tgtPG.Close()
	restoredData := filepath.Join(t.TempDir(), "restored-data")
	restoredKey := filepath.Join(t.TempDir(), "restored.key")
	if _, err := backup.Restore(ctx, backup.RestoreOptions{
		ArchivePath: bakPath, DataDir: restoredData, TargetKeyFile: restoredKey,
		AllowUnencrypted: true,
		DB: backup.DBTarget{
			Address: tgtPG.Address, Name: tgtPG.Name, Schema: "ds_panel",
			User: tgtPG.Migration, Password: tgtPG.MigrationPassword,
			RuntimeUser: tgtPG.Runtime, RuntimePassword: tgtPG.RuntimePassword, TLS: "disable",
		},
	}); err != nil {
		t.Fatalf("backup.Restore failed: %v", err)
	}
	if err := backup.Resume(ctx, restoredData, restoredKey); err != nil {
		t.Fatalf("backup.Resume failed: %v", err)
	}
	restoredOrigin := "https://" + acmetest.Host
	restoredAccess, err := ParseAccessWithMode(restoredOrigin, "", true)
	if err != nil {
		t.Fatal(err)
	}
	restoredHandler := New(Config{
		Gate:   install.NewGate(install.Store{Data: restoredData, KeyFile: restoredKey}),
		Access: restoredAccess,
	})
	rSite := httptest.NewRequest("GET", restoredOrigin+"/api/v1/site", nil)
	rSite.RemoteAddr = "127.0.0.1:52500"
	wRestoredSite := call(restoredHandler, rSite)
	if wRestoredSite.Code != 200 {
		t.Fatalf("restored GET /api/v1/site failed: %d %s", wRestoredSite.Code, wRestoredSite.Body.String())
	}
	var restoredSettings site.Settings
	_ = json.Unmarshal(wRestoredSite.Body.Bytes(), &restoredSettings)
	if restoredSettings.Name != `Nebula <Cloud>` || restoredSettings.LogoLight != afterJPG.LogoLight || restoredSettings.Favicon != afterSVG.Favicon {
		t.Fatalf("restored settings mismatch: %+v", restoredSettings)
	}
	rAsset := httptest.NewRequest("GET", restoredOrigin+restoredSettings.LogoLight, nil)
	rAsset.RemoteAddr = "127.0.0.1:52500"
	wRestoredAsset := call(restoredHandler, rAsset)
	if wRestoredAsset.Code != 200 || !bytes.Equal(wRestoredAsset.Body.Bytes(), jpgBytes) {
		t.Fatalf("restored site-asset failed: %d len=%d", wRestoredAsset.Code, wRestoredAsset.Body.Len())
	}

	// 9. DELETE /api/v1/admin/site-settings/assets/{kind} restores default & removes file from disk.
	var favKey string
	if err := db.QueryRowContext(ctx, "SELECT favicon_key FROM ds_panel.site_profile WHERE singleton").Scan(&favKey); err != nil || favKey == "" {
		t.Fatalf("missing favicon_key: %v", err)
	}
	afterDel := admin.doMethod("DELETE", "admin/site-settings/assets/favicon", nil, 200)
	if afterDel["favicon"] != "" {
		t.Fatalf("favicon not cleared: %+v", afterDel)
	}
	if _, err := os.Stat(filepath.Join(store.Data, "site-assets", favKey)); !os.IsNotExist(err) {
		t.Fatal("deleted favicon file still exists on disk")
	}
	if w := call(owner.h, local("GET", afterSVG.Favicon, "")); w.Code != http.StatusNotFound {
		t.Fatalf("deleted favicon expected 404, got %d", w.Code)
	}

	// 10. Audit logs recorded for update, upload, delete, and denied attempts.
	for _, action := range []string{"site.settings_update", "site.asset_upload", "site.asset_delete"} {
		var cnt int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM ds_panel.audit_logs WHERE action=$1 AND outcome='success'`, action).Scan(&cnt); err != nil || cnt < 1 {
			t.Fatalf("missing success audit log for %s: cnt=%d err=%v", action, cnt, err)
		}
	}
	var deniedCnt int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM ds_panel.audit_logs WHERE action IN ('site.settings_update','site.asset_upload','site.asset_delete') AND outcome='denied'`).Scan(&deniedCnt); err != nil || deniedCnt < 3 {
		t.Fatalf("missing denied audit logs: cnt=%d err=%v", deniedCnt, err)
	}
}
