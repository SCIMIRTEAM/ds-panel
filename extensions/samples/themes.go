package samples

import (
	"crypto/ed25519"
	"encoding/json"

	"ds-panel/internal/extensions"
)

func boolPtr(v bool) *bool { return &v }

func baseThemeDoc() extensions.Theme {
	var t extensions.Theme
	if err := json.Unmarshal(ThemeJSON, &t); err != nil {
		panic(err)
	}
	return t
}

func buildAreaTheme(m extensions.Manifest, t extensions.Theme, priv ed25519.PrivateKey) Bundle {
	themeRaw, err := json.Marshal(t)
	if err != nil {
		panic(err)
	}
	if _, err := extensions.ValidateTheme(themeRaw); err != nil {
		panic("sample area theme invalid (" + m.ID + "): " + err.Error())
	}
	manifestRaw, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	if _, err := extensions.ParseManifest(manifestRaw); err != nil {
		panic("sample area theme manifest invalid (" + m.ID + "): " + err.Error())
	}
	z := makeZip(map[string][]byte{"manifest.json": manifestRaw, "theme.json": themeRaw})
	return Bundle{ZipBytes: z, Envelope: extensions.SignPackage(z, m, "tide", priv), Manifest: m}
}

// HomeThemeBundle creates a TEST-ONLY signed sample theme scoped to the home (visitor) area.
func HomeThemeBundle(priv ed25519.PrivateKey) Bundle {
	t := baseThemeDoc()
	t.Areas = []string{"home"}
	t.Light["surface"] = "#fbfdfe"
	t.Light["surface-subtle"] = "#e8f2f5"
	t.Light["well"] = "#e8f2f5"
	t.Light["border"] = "#d2e4ea"
	t.Light["divider"] = "#d2e4ea"
	t.Light["brand-secondary"] = "#0f6a7d"
	t.Light["brand-hover"] = "#0d5969"
	t.Light["brand-soft"] = "#e1f3f7"
	t.Light["brand-navy"] = "#0c2b3b"
	t.Light["brand-navy-border"] = "#0c2b3b"
	t.Light["paper"] = "#0c2b3b"
	t.Light["heading"] = "#0c2b3b"
	t.Light["primary"] = "#0f6a7d"
	t.Light["link"] = "#0d5969"
	t.Light["segment"] = "#0c2b3b"
	t.Light["nav-active"] = "#0d5969"
	t.Light["chart-bar"] = "#0f6a7d"
	t.Light["chart-selected"] = "#38bdf8"

	t.Dark["surface"] = "#121c24"
	t.Dark["surface-subtle"] = "#192833"
	t.Dark["well"] = "#192833"
	t.Dark["border"] = "#263c4c"
	t.Dark["divider"] = "#263c4c"
	t.Dark["brand-secondary"] = "#5ed3f3"
	t.Dark["brand-hover"] = "#38bdf8"
	t.Dark["brand-soft"] = "rgb(56 189 248 / 16%)"
	t.Dark["brand-navy"] = "#0f2d3d"
	t.Dark["brand-navy-border"] = "#1f536e"
	t.Dark["paper"] = "#0f2d3d"
	t.Dark["primary"] = "#38bdf8"
	t.Dark["link"] = "#5ed3f3"
	t.Dark["segment"] = "#38bdf8"
	t.Dark["nav-active"] = "#5ed3f3"
	t.Dark["chart-bar"] = "#38bdf8"
	t.Dark["chart-selected"] = "#7dd3fc"

	t.Layout = map[string]int{
		"radius-card":    28,
		"radius-control": 20,
		"space-md":       14,
		"space-lg":       18,
	}
	t.Pages = &extensions.ThemePages{
		Home: &extensions.HomePageTheme{
			Variant:           "stacked",
			Headline:          "极光云服务门户",
			Subtitle:          "弹性算力、低延迟线路与全天候运维保障",
			FormTitle:         "账号登录",
			Notice:            "欢迎访问极光云门户，支持自助注册、订单管理与在线工单服务",
			ShowGlobe:         boolPtr(true),
			ShowStatus:        boolPtr(true),
			ShowAnnouncements: boolPtr(true),
			Sections:          []string{"notice", "access", "highlights", "announcements"},
			Highlights: []extensions.ThemeHighlight{
				{Title: "多区域节点", Description: "覆盖核心数据中心，稳定接入业务流量", Icon: "globe"},
				{Title: "分钟级交付", Description: "下单付款后自动编排与开通实例，无需人工等待", Icon: "cloud"},
				{Title: "账单清晰透明", Description: "余额与订单流水逐笔可查，到期续费提前提醒", Icon: "shield"},
			},
		},
	}

	m := extensions.Manifest{
		ManifestVersion: 1,
		ID:              "org.dspanel.aurora-home",
		Name:            "极光首页",
		Version:         "1.0.0",
		API:             "^1.0.0",
		Core:            ">=1.0.0 <2.0.0",
		Kind:            "theme",
		Entry:           "theme.json",
		Areas:           []string{"home"},
		Publisher:       TestOnlyPublisher,
		License:         "Apache-2.0",
		Capabilities:    []string{"ui.slot"},
		Hooks:           []extensions.ManifestHook{},
		Events:          []extensions.ManifestEvent{},
		Slots: []extensions.ManifestSlot{
			{Slot: "home.access.footer", View: "card", Label: "服务承诺", Value: "全天候在线工单响应与状态监控"},
		},
		Dependencies: map[string]string{},
	}
	return buildAreaTheme(m, t, priv)
}

// PortalThemeBundle creates a TEST-ONLY signed sample theme scoped to the user portal area.
func PortalThemeBundle(priv ed25519.PrivateKey) Bundle {
	t := baseThemeDoc()
	t.Areas = []string{"portal"}
	t.Light["surface"] = "#fcfcff"
	t.Light["surface-subtle"] = "#eeeff8"
	t.Light["well"] = "#eeeff8"
	t.Light["border"] = "#dde0f0"
	t.Light["divider"] = "#dde0f0"
	t.Light["brand-secondary"] = "#4338ca"
	t.Light["brand-hover"] = "#3730a3"
	t.Light["brand-soft"] = "#ebeafe"
	t.Light["brand-navy"] = "#1d1b49"
	t.Light["brand-navy-border"] = "#1d1b49"
	t.Light["paper"] = "#1d1b49"
	t.Light["heading"] = "#1d1b49"
	t.Light["primary"] = "#4338ca"
	t.Light["link"] = "#3730a3"
	t.Light["segment"] = "#1d1b49"
	t.Light["nav-active"] = "#3730a3"
	t.Light["chart-bar"] = "#4338ca"
	t.Light["chart-selected"] = "#818cf8"

	t.Dark["surface"] = "#171826"
	t.Dark["surface-subtle"] = "#212338"
	t.Dark["well"] = "#212338"
	t.Dark["border"] = "#323554"
	t.Dark["divider"] = "#323554"
	t.Dark["brand-secondary"] = "#a5b4fc"
	t.Dark["brand-hover"] = "#818cf8"
	t.Dark["brand-soft"] = "rgb(129 140 248 / 16%)"
	t.Dark["brand-navy"] = "#1e1c47"
	t.Dark["brand-navy-border"] = "#3b3780"
	t.Dark["paper"] = "#1e1c47"
	t.Dark["primary"] = "#818cf8"
	t.Dark["link"] = "#a5b4fc"
	t.Dark["segment"] = "#818cf8"
	t.Dark["nav-active"] = "#a5b4fc"
	t.Dark["chart-bar"] = "#818cf8"
	t.Dark["chart-selected"] = "#a5b4fc"

	t.Layout = map[string]int{
		"radius-card":    18,
		"radius-control": 12,
		"space-md":       10,
		"space-lg":       14,
	}
	t.Pages = &extensions.ThemePages{
		Portal: &extensions.PortalPageTheme{
			DashboardVariant:  "banner",
			NavStyle:          "compact-sidebar",
			WelcomeTitle:      "曜石用户工作台",
			WelcomeSubtitle:   "集中管理运行中的云主机、订单账单与技术支持进度",
			Notice:            "提示：实例列表支持一键同步远端状态与快捷续费",
			ShowGlobe:         boolPtr(false),
			ShowStatus:        boolPtr(true),
			ShowAnnouncements: boolPtr(true),
			ShowSecurity:      boolPtr(true),
			Sections:          []string{"hero", "slots", "announcements", "status", "security"},
			QuickLinks: []extensions.ThemeQuickLink{
				{Label: "选购云主机", Href: "/shop", Icon: "shop"},
				{Label: "钱包与充值", Href: "/wallet", Icon: "wallet"},
				{Label: "提交工单", Href: "/tickets", Icon: "ticket"},
				{Label: "账号安全", Href: "/account", Icon: "shield"},
			},
		},
	}

	m := extensions.Manifest{
		ManifestVersion: 1,
		ID:              "org.dspanel.nebula-portal",
		Name:            "曜石门户",
		Version:         "1.0.0",
		API:             "^1.0.0",
		Core:            ">=1.0.0 <2.0.0",
		Kind:            "theme",
		Entry:           "theme.json",
		Areas:           []string{"portal"},
		Publisher:       TestOnlyPublisher,
		License:         "Apache-2.0",
		Capabilities:    []string{"ui.slot"},
		Hooks:           []extensions.ManifestHook{},
		Events:          []extensions.ManifestEvent{},
		Slots: []extensions.ManifestSlot{
			{Slot: "portal.dashboard.cards", View: "card", Label: "工作台提示", Value: "已启用曜石门户主题，可通过下方快捷入口直达常用功能"},
		},
		Dependencies: map[string]string{},
	}
	return buildAreaTheme(m, t, priv)
}

// AdminThemeBundle creates a TEST-ONLY signed sample theme scoped to the admin backoffice area.
func AdminThemeBundle(priv ed25519.PrivateKey) Bundle {
	t := baseThemeDoc()
	t.Areas = []string{"admin"}
	t.Light["surface"] = "#fbfefd"
	t.Light["surface-subtle"] = "#e8f3f0"
	t.Light["well"] = "#e8f3f0"
	t.Light["border"] = "#cfe3dd"
	t.Light["divider"] = "#cfe3dd"
	t.Light["brand-secondary"] = "#0f6e64"
	t.Light["brand-hover"] = "#0c5951"
	t.Light["brand-soft"] = "#e1f4ef"
	t.Light["brand-navy"] = "#0e2e2a"
	t.Light["brand-navy-border"] = "#0e2e2a"
	t.Light["paper"] = "#0e2e2a"
	t.Light["heading"] = "#0e2e2a"
	t.Light["primary"] = "#0f6e64"
	t.Light["link"] = "#0c5951"
	t.Light["segment"] = "#0e2e2a"
	t.Light["nav-active"] = "#0c5951"
	t.Light["chart-bar"] = "#0f6e64"
	t.Light["chart-selected"] = "#2dd4bf"

	t.Dark["surface"] = "#121f1e"
	t.Dark["surface-subtle"] = "#192b29"
	t.Dark["well"] = "#192b29"
	t.Dark["border"] = "#274340"
	t.Dark["divider"] = "#274340"
	t.Dark["brand-secondary"] = "#5eead4"
	t.Dark["brand-hover"] = "#2dd4bf"
	t.Dark["brand-soft"] = "rgb(45 212 191 / 16%)"
	t.Dark["brand-navy"] = "#0f2e2b"
	t.Dark["brand-navy-border"] = "#1f5953"
	t.Dark["paper"] = "#0f2e2b"
	t.Dark["primary"] = "#2dd4bf"
	t.Dark["link"] = "#5eead4"
	t.Dark["segment"] = "#2dd4bf"
	t.Dark["nav-active"] = "#5eead4"
	t.Dark["chart-bar"] = "#2dd4bf"
	t.Dark["chart-selected"] = "#5eead4"

	t.Layout = map[string]int{
		"radius-card":    18,
		"radius-control": 12,
		"space-md":       10,
		"space-lg":       14,
	}
	t.Pages = &extensions.ThemePages{
		Admin: &extensions.AdminPageTheme{
			ShellVariant:    "tinted",
			OverviewVariant: "two-col",
			HeaderBadge:     "青瓷运维",
			BannerTitle:     "青瓷运营指挥台",
			BannerSubtitle:  "集中巡检订单交付、账本对账、上游实例与工单队列",
			Notice:          "巡检提醒：请定期核对挂账异常款与待人工处置的上游操作",
			ShowHero:        boolPtr(true),
			ShowBadges:      boolPtr(true),
			Sections:        []string{"operations", "tickets", "orders", "ledger", "jobs", "announcements"},
		},
	}

	m := extensions.Manifest{
		ManifestVersion: 1,
		ID:              "org.dspanel.celadon-admin",
		Name:            "青瓷后台",
		Version:         "1.0.0",
		API:             "^1.0.0",
		Core:            ">=1.0.0 <2.0.0",
		Kind:            "theme",
		Entry:           "theme.json",
		Areas:           []string{"admin"},
		Publisher:       TestOnlyPublisher,
		License:         "Apache-2.0",
		Capabilities:    []string{"ui.slot"},
		Hooks:           []extensions.ManifestHook{},
		Events:          []extensions.ManifestEvent{},
		Slots: []extensions.ManifestSlot{
			{Slot: "admin.plugin.settings", View: "metric", Label: "后台主题模式", Value: "青瓷运维"},
		},
		Dependencies: map[string]string{},
	}
	return buildAreaTheme(m, t, priv)
}
