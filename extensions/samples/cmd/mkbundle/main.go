// Command mkbundle prints deterministic TEST-ONLY signed sample plugin bundles
// as JSON for local end-to-end tests. Never use TEST-ONLY keys in production.
package main

import (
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
	out := map[string]any{
		"keyId":     samples.TestOnlyKeyID,
		"publisher": samples.TestOnlyPublisher,
		"publicKey": samples.TestOnlyPublicKeyBase64(),
		"v1":        pack(samples.SampleV1()),
		"v2":        pack(samples.SampleV2()),
		"v2Fail":    pack(samples.SampleV2FailUpgrade()),
		"badSig":    pack(samples.SampleBadSignature()),
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}
