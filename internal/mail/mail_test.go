package mail

import (
	"strings"
	"testing"
	"time"

	"ds-panel/internal/site"
)

func TestRenderTemplatesAndBranding(t *testing.T) {
	fixed := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	settings := site.Settings{
		Name:            "星云 <Cloud>",
		Subtitle:        "高效云基础设施",
		LogoLight:       "/site-assets/logo-light?v=abc123",
		Footer:          "© 2026 星云网络",
		ICP:             "沪ICP备123456号",
		ContactEmail:    "help@example.invalid",
		ContactQQ:       "888888",
		ContactTelegram: "@xingyun",
		ContactPhone:    "400-123-4567",
		Language:        "zh-TW",
		Timezone:        "Asia/Tokyo", // UTC+9 -> 21:00:00
		Currency:        "JPY",
		CurrencySymbol:  "JP¥",
	}

	// Raster logo included as <img> with alt fallback + escaped HTML.
	ctxRaster := SiteContext{Settings: settings, Origin: "https://panel.example.com", LogoIsSVG: false}
	for _, tpl := range []string{TemplateWelcome, TemplatePasswordReset, TemplateOrderNotice} {
		msg, err := Render(tpl, ctxRaster, PreviewData(tpl, ctxRaster, fixed))
		if err != nil {
			t.Fatalf("render %s failed: %v", tpl, err)
		}
		if !strings.Contains(msg.Subject, "星云 <Cloud>") {
			t.Fatalf("%s subject missing site name: %q", tpl, msg.Subject)
		}
		if !strings.Contains(msg.Text, "2026-12-31 21:00:00 JST (Asia/Tokyo)") {
			t.Fatalf("%s text missing converted timezone: %s", tpl, msg.Text)
		}
		if !strings.Contains(msg.HTML, `<html lang="zh-TW">`) {
			t.Fatalf("%s HTML missing lang: %s", tpl, msg.HTML)
		}
		if !strings.Contains(msg.HTML, `src="https://panel.example.com/site-assets/logo-light?v=abc123"`) {
			t.Fatalf("%s HTML missing raster logo img: %s", tpl, msg.HTML)
		}
		if strings.Contains(msg.HTML, "星云 <Cloud>") {
			t.Fatalf("%s HTML failed to escape site name", tpl)
		}
		if !strings.Contains(msg.HTML, "星云 &lt;Cloud&gt;") {
			t.Fatalf("%s HTML missing escaped site name", tpl)
		}
		if !strings.Contains(msg.HTML, "沪ICP备123456号") || !strings.Contains(msg.HTML, "help@example.invalid") {
			t.Fatalf("%s HTML missing footer/contact", tpl)
		}
		if tpl == TemplateOrderNotice && !strings.Contains(msg.Text, "JP¥99.00") {
			t.Fatalf("order notice missing custom currency symbol: %s", msg.Text)
		}
	}

	// SVG logo is omitted from HTML <img> (poor mail client compatibility), falling back to site name.
	ctxSVG := SiteContext{Settings: settings, Origin: "https://panel.example.com", LogoIsSVG: true}
	msgSVG, err := Render(TemplateWelcome, ctxSVG, PreviewData(TemplateWelcome, ctxSVG, fixed))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msgSVG.HTML, "<img ") {
		t.Fatalf("SVG logo should not be embedded as <img> in email HTML: %s", msgSVG.HTML)
	}
	if !strings.Contains(msgSVG.HTML, "星云 &lt;Cloud&gt;") {
		t.Fatalf("SVG fallback site name missing: %s", msgSVG.HTML)
	}

	if _, err := Render("nonexistent", ctxRaster, TemplateData{}); err != ErrInvalidTemplate {
		t.Fatalf("expected ErrInvalidTemplate, got %v", err)
	}
}
