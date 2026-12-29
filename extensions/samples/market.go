package samples

import (
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/json"

	"ds-panel/internal/extensions"
)

//go:embed theme.json
var ThemeJSON []byte

func ThemeBundle(version string, priv ed25519.PrivateKey) Bundle {
	m := extensions.Manifest{
		ManifestVersion: 1, ID: "org.dspanel.tide", Name: "潮汐", Version: version, API: "^1.0.0", Core: ">=1.0.0 <2.0.0",
		Publisher: TestOnlyPublisher, License: "Apache-2.0", Kind: "theme", Entry: "theme.json",
		Capabilities: []string{}, Hooks: []extensions.ManifestHook{}, Events: []extensions.ManifestEvent{}, Slots: []extensions.ManifestSlot{}, Dependencies: map[string]string{},
	}
	if version != "1.0.0" {
		m.Capabilities = []string{"ui.slot"}
		m.Slots = []extensions.ManifestSlot{
			{Slot: "portal.dashboard.cards", View: "card", Label: "服务指南", Value: "可在我的服务器查看实例状态"},
			{Slot: "portal.dashboard.cards", View: "action", Label: "返回顶部", Action: "scroll-top"},
			{Slot: "portal.service.summary", View: "link", Label: "查看我的工单", Href: "/tickets"},
			{Slot: "admin.order.sidebar", View: "badge", Label: "订单助手"},
			{Slot: "admin.plugin.settings", View: "metric", Label: "主题版本", Value: version},
		}
	}
	raw, _ := json.Marshal(m)
	z := makeZip(map[string][]byte{"manifest.json": raw, "theme.json": ThemeJSON})
	return Bundle{z, extensions.SignPackage(z, m, "tide", priv), m}
}

func Entry(b Bundle) extensions.CatalogEntry {
	m := b.Manifest
	e := extensions.CatalogEntry{SignatureEnvelope: b.Envelope, Name: m.Name, Kind: m.Kind, License: m.License, API: m.API, Core: m.Core, Capabilities: m.Capabilities,
		Changelog: "调整图表配色与卡片间距", DataDestination: "仅在本站展示", DisableImpact: "恢复内置外观并移除界面插槽"}
	e.PublishedAt = "2026-01-01T00:00:00Z"
	return e
}

func SignedCatalog(priv ed25519.PrivateKey, entries ...extensions.CatalogEntry) extensions.Catalog {
	c := extensions.Catalog{KeyID: "tide", Entries: entries}
	c.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, extensions.CatalogSigningPayload(c)))
	return c
}
