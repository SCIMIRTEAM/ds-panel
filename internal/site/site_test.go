package site

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{R: 0x33, G: 0x6A, B: 0xB5, A: 0xFF})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 0x33, G: 0x6A, B: 0xB5, A: 0xFF})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeWebPVP8L(w, h int) []byte {
	// Minimal valid VP8L lossless WebP container with valid dimensions header.
	var payload [8]byte
	payload[0] = 0x2f // VP8L signature
	bits := uint32((w - 1) & 0x3fff)
	bits |= uint32((h-1)&0x3fff) << 14
	binary.LittleEndian.PutUint32(payload[1:5], bits)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString("VP8L")
	binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload[:])
	return buf.Bytes()
}

func TestDefaultsAndCurrencySymbols(t *testing.T) {
	d := Defaults()
	if d.Name != "DS-Panel" || d.Language != "zh-CN" || d.Timezone != "Asia/Shanghai" ||
		d.Currency != "CNY" || d.CurrencySymbol != "¥" || d.Revision != 1 {
		t.Fatalf("unexpected defaults: %+v", d)
	}
	cases := map[string]string{
		"CNY": "¥", "JPY": "¥", "USD": "$", "EUR": "€", "GBP": "£",
		"HKD": "HK$", "TWD": "NT$", "SGD": "S$", "KRW": "₩",
	}
	for cur, want := range cases {
		if got := DefaultCurrencySymbol(cur); got != want {
			t.Fatalf("DefaultCurrencySymbol(%q)=%q, want %q", cur, got, want)
		}
	}
}

func TestValidateUpdate(t *testing.T) {
	clean, err := ValidateUpdate(UpdateInput{
		Name:            "  ",
		Subtitle:        " 云服务控制台 ",
		Description:     "第一行\r\n第二行",
		Footer:          "Copyright 2026",
		ICP:             "京ICP备00000000号",
		ContactEmail:    "Support@Example.COM",
		ContactQQ:       "123456789",
		ContactTelegram: "@dspanel_support",
		ContactPhone:    "400-000-0000",
		SEOTitle:        "云面板 $9.99",
		SEODescription:  "多行\n描述",
		SEOKeywords:     "cloud, panel",
		Language:        "zh-TW",
		Timezone:        "Asia/Tokyo",
		CurrencySymbol:  "NT$",
	})
	if err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if clean.Name != "DS-Panel" || clean.ContactEmail != "support@example.com" ||
		clean.Description != "第一行\n第二行" || clean.SEODescription != "多行 描述" ||
		clean.Language != "zh-TW" || clean.Timezone != "Asia/Tokyo" {
		t.Fatalf("unexpected cleaned update: %+v", clean)
	}

	for name, in := range map[string]UpdateInput{
		"long_name":        {Name: strings.Repeat("a", 81), Timezone: "UTC"},
		"ctrl_name":        {Name: "bad\x00name", Timezone: "UTC"},
		"bad_email":        {Name: "ok", ContactEmail: "not-an-email", Timezone: "UTC"},
		"js_telegram":      {Name: "ok", ContactTelegram: "javascript:alert(1)", Timezone: "UTC"},
		"bad_language":     {Name: "ok", Language: "en-US", Timezone: "UTC"},
		"bad_timezone":     {Name: "ok", Timezone: "Mars/Olympus"},
		"local_timezone":   {Name: "ok", Timezone: "Local"},
		"long_symbol":      {Name: "ok", Timezone: "UTC", CurrencySymbol: strings.Repeat("$", 17)},
		"long_seo_title":   {Name: "ok", Timezone: "UTC", SEOTitle: strings.Repeat("标", 121)},
		"long_description": {Name: "ok", Timezone: "UTC", Description: strings.Repeat("字", 501)},
	} {
		if _, err := ValidateUpdate(in); err == nil {
			t.Fatalf("case %s: expected validation error", name)
		}
	}
}

func TestValidateAndSanitizeAssets(t *testing.T) {
	// Valid PNG, JPEG, WebP, SVG (including repo default logo.svg).
	if asset, err := ValidateAndSanitizeAsset(makePNG(t, 16, 16)); err != nil || asset.MIME != "image/png" || len(asset.Digest) != 64 {
		t.Fatalf("valid PNG failed: %v %+v", err, asset)
	}
	if asset, err := ValidateAndSanitizeAsset(makeJPEG(t, 16, 16)); err != nil || asset.MIME != "image/jpeg" {
		t.Fatalf("valid JPEG failed: %v %+v", err, asset)
	}
	if asset, err := ValidateAndSanitizeAsset(makeWebPVP8L(32, 32)); err != nil || asset.MIME != "image/webp" {
		t.Fatalf("valid WebP failed: %v %+v", err, asset)
	}

	safeSVG := `<?xml version="1.0" encoding="UTF-8"?>
<!-- editor comment -->
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">
  <metadata><unknown>strip me</unknown></metadata>
  <style>@media (prefers-color-scheme: dark) { .b { fill: #fff; } }</style>
  <defs>
    <mask id="arc"><rect width="64" height="64" fill="#fff"/></mask>
    <linearGradient id="g"><stop offset="0%" stop-color="#336AB5"/><stop offset="100%" stop-color="#4C8CE0"/></linearGradient>
  </defs>
  <path class="b" mask="url(#arc)" style="fill: url(#g); opacity: 0.9" d="M4 4H60V60H4Z"/>
  <use href="#arc"/>
</svg>`
	asset, err := ValidateAndSanitizeAsset([]byte(safeSVG))
	if err != nil || asset.MIME != "image/svg+xml" {
		t.Fatalf("valid SVG failed: %v", err)
	}
	outSVG := string(asset.Data)
	for _, forbidden := range []string{"<style", "<metadata", "editor comment", "<?xml", "style="} {
		if strings.Contains(outSVG, forbidden) {
			t.Fatalf("sanitized SVG still contains %q: %s", forbidden, outSVG)
		}
	}
	for _, expected := range []string{`xmlns="http://www.w3.org/2000/svg"`, `mask="url(#arc)"`, `fill="url(#g)"`, `opacity="0.9"`, `href="#arc"`} {
		if !strings.Contains(outSVG, expected) {
			t.Fatalf("sanitized SVG missing %q: %s", expected, outSVG)
		}
	}
	// Existing repo default logo SVG sanitizes cleanly.
	if defaultLogo, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "assets", "logo.svg")); err == nil {
		cleanedDefault, err := ValidateAndSanitizeAsset(defaultLogo)
		if err != nil || cleanedDefault.MIME != "image/svg+xml" || strings.Contains(string(cleanedDefault.Data), "<style") {
			t.Fatalf("default logo.svg failed sanitization: %v", err)
		}
	}

	// Oversized file > 2 MiB -> 413
	oversized := bytes.Repeat([]byte{'A'}, MaxAssetBytes+1)
	if _, err := ValidateAndSanitizeAsset(oversized); err != ErrAssetTooBig {
		t.Fatalf("expected ErrAssetTooBig, got %v", err)
	}

	// Invalid / spoofed non-images
	for name, payload := range map[string][]byte{
		"empty":          nil,
		"plain_text":     []byte("hello world"),
		"html":           []byte("<!doctype html><html><body><script>alert(1)</script></body></html>"),
		"fake_png":       []byte("\x89PNG\r\n\x1a\n<script>alert(1)</script>"),
		"fake_jpeg":      []byte("\xff\xd8\xff\xe0not-a-jpeg"),
		"fake_webp":      []byte("RIFF\x10\x00\x00\x00WEBP<script>"),
		"gif_disallowed": []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\xff\xff\xff\x00\x00\x00!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"),
	} {
		if _, err := ValidateAndSanitizeAsset(payload); err == nil {
			t.Fatalf("invalid asset %s was accepted", name)
		}
	}

	// Malicious SVG rejection matrix
	maliciousSVGs := map[string]string{
		"script_tag":       `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"script_upper":     `<svg xmlns="http://www.w3.org/2000/svg"><SCRIPT>alert(1)</SCRIPT></svg>`,
		"script_in_meta":   `<svg xmlns="http://www.w3.org/2000/svg"><metadata><script>alert(1)</script></metadata></svg>`,
		"onload_attr":      `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect width="10" height="10"/></svg>`,
		"onclick_attr":     `<svg xmlns="http://www.w3.org/2000/svg"><rect ONCLICK="alert(1)" width="10" height="10"/></svg>`,
		"foreign_object":   `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject width="10" height="10"><body xmlns="http://www.w3.org/1999/xhtml"><iframe src="https://evil.example"/></body></foreignObject></svg>`,
		"doctype_entity":   `<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg"><text>&xxe;</text></svg>`,
		"xml_stylesheet":   `<?xml version="1.0"?><?xml-stylesheet type="text/xsl" href="https://evil.example/x.xsl"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
		"external_use":     `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="https://evil.example/a.svg#x"/></svg>`,
		"js_href_use":      `<svg xmlns="http://www.w3.org/2000/svg"><use href="javascript:alert(1)"/></svg>`,
		"anchor_js":        `<svg xmlns="http://www.w3.org/2000/svg"><a href="javascript:alert(1)"><rect width="10" height="10"/></a></svg>`,
		"image_external":   `<svg xmlns="http://www.w3.org/2000/svg"><image href="https://evil.example/x.png" width="10" height="10"/></svg>`,
		"external_url":     `<svg xmlns="http://www.w3.org/2000/svg"><rect fill="url(https://evil.example/x.svg#g)" width="10" height="10"/></svg>`,
		"css_import":       `<svg xmlns="http://www.w3.org/2000/svg"><style>@import url("https://evil.example/x.css");</style><rect width="10" height="10"/></svg>`,
		"css_comment_obf":  `<svg xmlns="http://www.w3.org/2000/svg"><style>@im/*x*/port "https://evil.example/x.css";</style><rect width="10" height="10"/></svg>`,
		"css_expression":   `<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill: expr/*a*/ession(alert(1))" width="10" height="10"/></svg>`,
		"css_style_url":    `<svg xmlns="http://www.w3.org/2000/svg"><rect style="background:url(javascript:alert(1))" width="10" height="10"/></svg>`,
		"smil_animate":     `<svg xmlns="http://www.w3.org/2000/svg"><animate attributeName="href" values="javascript:alert(1)"/></svg>`,
		"smil_set":         `<svg xmlns="http://www.w3.org/2000/svg"><set attributeName="onmouseover" to="alert(1)"/></svg>`,
		"xhtml_namespace":  `<svg xmlns="http://www.w3.org/2000/svg" xmlns:h="http://www.w3.org/1999/xhtml"><h:div>evil</h:div></svg>`,
		"trailing_garbage": `<svg xmlns="http://www.w3.org/2000/svg"></svg><script>alert(1)</script>`,
	}
	for name, payload := range maliciousSVGs {
		if _, err := ValidateAndSanitizeAsset([]byte(payload)); err == nil {
			t.Fatalf("malicious SVG %q was NOT rejected", name)
		}
	}
}

func TestAssetStoreAtomicAndSymlinkProtection(t *testing.T) {
	dataDir := t.TempDir()
	store := NewAssetStore(dataDir)
	pngBytes := makePNG(t, 8, 8)
	validated, err := ValidateAndSanitizeAsset(pngBytes)
	if err != nil {
		t.Fatal(err)
	}

	key, err := store.Save(validated.Data)
	if err != nil {
		t.Fatalf("save failed: %v", err)
	}
	got, err := store.Read(key, validated.Digest)
	if err != nil || !bytes.Equal(got, validated.Data) {
		t.Fatalf("read failed: %v", err)
	}
	// Wrong digest rejected
	if _, err := store.Read(key, strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected digest mismatch failure")
	}
	// Traversal keys rejected
	for _, badKey := range []string{"../escape", "a/b", "", "short", strings.Repeat("g", 64)} {
		if _, err := store.Read(badKey, ""); err == nil {
			t.Fatalf("bad key %q accepted", badKey)
		}
	}
	// Symlink file inside site-assets rejected on Read and never removed on DeleteBestEffort
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	symKey := strings.Repeat("a", 64)
	if err := os.Symlink(outside, filepath.Join(store.Dir, symKey)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(symKey, ""); err == nil {
		t.Fatal("symlink file read succeeded")
	}
	store.DeleteBestEffort(symKey)
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("symlink target outside dir was deleted")
	}
	// Symlinked site-assets directory refused on Save
	badData := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(badData, "site-assets")); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAssetStore(badData).Save(validated.Data); err == nil {
		t.Fatal("save succeeded into symlinked site-assets directory")
	}

	store.DeleteBestEffort(key)
	if _, err := store.Read(key, ""); err == nil {
		t.Fatal("deleted asset still readable")
	}
}

func TestInjectHTML(t *testing.T) {
	base := []byte(`<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <link rel="icon" href="/mark.svg" />
    <title>DS-Panel</title>
  </head>
  <body><div id="app"></div></body>
</html>`)

	s := Settings{
		Name:           `My <Cloud> $9`,
		SEOTitle:       `</title><script>alert(1)</script> $1`,
		SEODescription: `Best "VPS" & <Host>`,
		SEOKeywords:    `vps, "cloud"`,
		Language:       "zh-TW",
		Favicon:        "/site-assets/favicon?v=0123456789abcdef",
	}
	got := string(InjectHTML(base, s))

	if !strings.Contains(got, `<html lang="zh-TW">`) {
		t.Fatalf("lang not updated: %s", got)
	}
	if strings.Contains(got, "<script>alert(1)</script>") {
		t.Fatalf("unescaped script in HTML: %s", got)
	}
	if !strings.Contains(got, `<title>&lt;/title&gt;&lt;script&gt;alert(1)&lt;/script&gt; $1</title>`) {
		t.Fatalf("escaped title missing: %s", got)
	}
	if !strings.Contains(got, `<meta name="description" content="Best &#34;VPS&#34; &amp; &lt;Host&gt;" />`) {
		t.Fatalf("escaped description missing: %s", got)
	}
	if !strings.Contains(got, `<meta name="keywords" content="vps, &#34;cloud&#34;" />`) {
		t.Fatalf("escaped keywords missing: %s", got)
	}
	if !strings.Contains(got, `<link rel="icon" href="/site-assets/favicon?v=0123456789abcdef" />`) {
		t.Fatalf("favicon not updated: %s", got)
	}
	// Original slice untouched
	if !strings.Contains(string(base), `<title>DS-Panel</title>`) {
		t.Fatal("input slice was mutated")
	}
}
