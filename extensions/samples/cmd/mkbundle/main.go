// Command mkbundle prints TEST-ONLY signed sample plugin bundles
// as JSON for local end-to-end tests. Never use TEST-ONLY keys in production.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"

	"ds-panel/extensions/samples"
	"ds-panel/internal/extensions"
)

type bundleJSON struct {
	PackageBase64 string                       `json:"packageBase64"`
	Envelope      extensions.SignatureEnvelope `json:"envelope"`
}

func pack(b samples.Bundle) bundleJSON {
	return bundleJSON{
		PackageBase64: base64.StdEncoding.EncodeToString(b.ZipBytes),
		Envelope:      b.Envelope,
	}
}

func main() {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}
	t1, t2 := samples.ThemeBundle("1.0.0", priv), samples.ThemeBundle("1.1.0", priv)
	homeTheme := samples.HomeThemeBundle(priv)
	portalTheme := samples.PortalThemeBundle(priv)
	adminTheme := samples.AdminThemeBundle(priv)
	e1, e2 := samples.Entry(t1), samples.Entry(t2)
	catalog := samples.SignedCatalog(priv, e1, e2)
	e1.Revoked = true
	out := map[string]any{
		"themeKey":       base64.StdEncoding.EncodeToString(pub),
		"themeV1":        pack(t1),
		"themeV2":        pack(t2),
		"homeTheme":      pack(homeTheme),
		"portalTheme":    pack(portalTheme),
		"adminTheme":     pack(adminTheme),
		"catalog":        catalog,
		"revokedCatalog": samples.SignedCatalog(priv, e1, e2),
		"keyId":          samples.TestOnlyKeyID,
		"publisher":      samples.TestOnlyPublisher,
		"publicKey":      samples.TestOnlyPublicKeyBase64(),
		"v1":             pack(samples.SampleV1()),
		"v2":             pack(samples.SampleV2()),
		"v2Fail":         pack(samples.SampleV2FailUpgrade()),
		"badSig":         pack(samples.SampleBadSignature()),
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}
