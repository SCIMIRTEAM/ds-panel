package samples

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"

	"ds-panel/internal/extensions"
)

// TestOnlyKeyID identifies the deterministic TEST-ONLY Ed25519 signing keypair
// for sample packages. It is NEVER registered as a default trust root and is
// rejected in production environments.
const (
	TestOnlyKeyID     = "test-only-sample-key-2026"
	TestOnlyPublisher = "DS-Panel-Sample"
)

// TestOnlyKeyPair derives a deterministic TEST-ONLY Ed25519 keypair for
// reproducible local sample packages and integration tests.
func TestOnlyKeyPair() (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := sha256.Sum256([]byte("ds-panel:stage08:test-only-signing-seed:not-for-production"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv.Public().(ed25519.PublicKey), priv
}

func TestOnlyPublicKeyBase64() string {
	pub, _ := TestOnlyKeyPair()
	return base64.StdEncoding.EncodeToString(pub)
}

type Bundle struct {
	ZipBytes []byte
	Envelope extensions.SignatureEnvelope
	Manifest extensions.Manifest
}

func makeZip(files map[string][]byte) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			panic(err)
		}
		if _, err := w.Write(content); err != nil {
			panic(err)
		}
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func buildSigned(manifestRaw, schemaRaw, wasmBytes []byte, tamperSig bool) Bundle {
	m, err := extensions.ParseManifest(manifestRaw)
	if err != nil {
		panic("sample manifest invalid: " + err.Error())
	}
	files := map[string][]byte{
		"manifest.json": manifestRaw,
		m.Entry:         wasmBytes,
	}
	if m.Settings != nil && len(schemaRaw) > 0 {
		files[m.Settings.Path] = schemaRaw
	}
	z := makeZip(files)
	_, priv := TestOnlyKeyPair()
	env := extensions.SignPackage(z, m, TestOnlyKeyID, priv)
	if tamperSig {
		env.Signature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	}
	return Bundle{ZipBytes: z, Envelope: env, Manifest: m}
}

const sampleSchemaV1 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "required": ["endpointId", "credentialRef", "timeoutSeconds", "syncMinutes", "regionMode"],
  "properties": {
    "endpointId": {
      "type": "string",
      "minLength": 1,
      "x-ui": { "widget": "authorized-endpoint", "label": "授权端点" }
    },
    "credentialRef": {
      "type": "string",
      "minLength": 1,
      "x-secret": true,
      "x-ui": { "widget": "secret", "label": "访问凭据" }
    },
    "timeoutSeconds": {
      "type": "integer",
      "minimum": 2,
      "maximum": 15,
      "default": 8,
      "x-ui": { "label": "超时秒数" }
    },
    "syncMinutes": {
      "type": "integer",
      "minimum": 5,
      "maximum": 1440,
      "default": 15,
      "x-ui": { "label": "同步间隔（分钟）" }
    },
    "regionMode": {
      "enum": ["fixed", "mapped"],
      "default": "mapped",
      "x-ui": { "label": "区域模式" }
    },
    "regionCode": {
      "type": "string",
      "minLength": 1,
      "maxLength": 32,
      "x-ui": { "label": "固定区域代码" }
    }
  },
  "if": {
    "properties": { "regionMode": { "const": "fixed" } }
  },
  "then": {
    "required": ["regionCode"]
  }
}`

const sampleSchemaV2 = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "required": ["endpointId", "credentialRef", "timeoutSeconds", "syncMinutes", "regionMode"],
  "properties": {
    "endpointId": {
      "type": "string",
      "minLength": 1,
      "x-ui": { "widget": "authorized-endpoint", "label": "授权端点" }
    },
    "credentialRef": {
      "type": "string",
      "minLength": 1,
      "x-secret": true,
      "x-ui": { "widget": "secret", "label": "访问凭据" }
    },
    "timeoutSeconds": {
      "type": "integer",
      "minimum": 2,
      "maximum": 15,
      "default": 10,
      "x-ui": { "label": "超时秒数" }
    },
    "syncMinutes": {
      "type": "integer",
      "minimum": 5,
      "maximum": 1440,
      "default": 15,
      "x-ui": { "label": "同步间隔（分钟）" }
    },
    "regionMode": {
      "enum": ["fixed", "mapped"],
      "default": "mapped",
      "x-ui": { "label": "区域模式" }
    },
    "regionCode": {
      "type": "string",
      "minLength": 1,
      "maxLength": 32,
      "x-ui": { "label": "固定区域代码" }
    },
    "featureFlag": {
      "type": "boolean",
      "default": true,
      "x-ui": { "label": "启用增强校验" }
    }
  },
  "if": {
    "properties": { "regionMode": { "const": "fixed" } }
  },
  "then": {
    "required": ["regionCode"]
  }
}`

func SampleV1() Bundle {
	manifest := `{
  "manifestVersion": 1,
  "id": "org.dspanel.sample",
  "name": "通用示例扩展",
  "version": "1.0.0",
  "api": "^1.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "upstream",
  "entry": "module.wasm",
  "publisher": "DS-Panel-Sample",
  "license": "Apache-2.0",
  "settings": { "path": "settings.schema.json", "version": 1 },
  "capabilities": ["upstream.lifecycle", "upstream.catalog", "settings.read", "kv.own", "events.subscribe"],
  "hooks": [
    { "name": "order.beforeCreate", "handler": "beforeOrder", "priority": 10 },
    { "name": "service.beforeTerminate", "handler": "beforeTerminate", "priority": 10 },
    { "name": "catalog.decorate", "handler": "decorateCatalog", "priority": 10 },
    { "name": "service.decorate", "handler": "decorateService", "priority": 10 }
  ],
  "events": [
    { "type": "order.paid", "handler": "onOrderPaid" }
  ],
  "slots": [],
  "dependencies": {}
}`
	return buildSigned([]byte(manifest), []byte(sampleSchemaV1), BuildSampleWasm("v1"), false)
}

func SampleV2() Bundle {
	manifest := `{
  "manifestVersion": 1,
  "id": "org.dspanel.sample",
  "name": "通用示例扩展",
  "version": "2.0.0",
  "api": "^1.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "upstream",
  "entry": "module.wasm",
  "publisher": "DS-Panel-Sample",
  "license": "Apache-2.0",
  "settings": { "path": "settings.schema.json", "version": 2 },
  "capabilities": ["upstream.lifecycle", "upstream.catalog", "settings.read", "kv.own", "events.subscribe", "ui.slot"],
  "hooks": [
    { "name": "order.beforeCreate", "handler": "beforeOrder", "priority": 10 },
    { "name": "service.beforeTerminate", "handler": "beforeTerminate", "priority": 10 },
    { "name": "catalog.decorate", "handler": "decorateCatalog", "priority": 10 },
    { "name": "service.decorate", "handler": "decorateService", "priority": 10 }
  ],
  "events": [
    { "type": "order.paid", "handler": "onOrderPaid" }
  ],
  "slots": [
    { "slot": "portal.service.summary", "view": "link", "label": "查看服务工单", "href": "/tickets" }
  ],
  "dependencies": {}
}`
	return buildSigned([]byte(manifest), []byte(sampleSchemaV2), BuildSampleWasm("v2"), false)
}

func SampleV2FailUpgrade() Bundle {
	manifest := `{
  "manifestVersion": 1,
  "id": "org.dspanel.sample",
  "name": "通用示例扩展",
  "version": "2.1.0",
  "api": "^1.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "upstream",
  "entry": "module.wasm",
  "publisher": "DS-Panel-Sample",
  "license": "Apache-2.0",
  "settings": { "path": "settings.schema.json", "version": 2 },
  "capabilities": ["upstream.lifecycle", "upstream.catalog", "settings.read", "kv.own", "events.subscribe"],
  "hooks": [
    { "name": "order.beforeCreate", "handler": "beforeOrder", "priority": 10 }
  ],
  "events": [
    { "type": "order.paid", "handler": "onOrderPaid" }
  ],
  "slots": [],
  "dependencies": {}
}`
	return buildSigned([]byte(manifest), []byte(sampleSchemaV2), BuildSampleWasm("v2_fail"), false)
}

func SampleBadSignature() Bundle {
	manifest := `{
  "manifestVersion": 1,
  "id": "org.dspanel.badsign",
  "name": "错误签名示例",
  "version": "1.0.0",
  "api": "^1.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "extension",
  "entry": "module.wasm",
  "publisher": "DS-Panel-Sample",
  "license": "Apache-2.0",
  "capabilities": ["settings.read"],
  "hooks": [],
  "events": [],
  "slots": [],
  "dependencies": {}
}`
	return buildSigned([]byte(manifest), nil, BuildSampleWasm("v1"), true)
}

func SampleFault(id, name, faultKind string, caps []string, hooks []extensions.ManifestHook) Bundle {
	m := extensions.Manifest{
		ManifestVersion: 1,
		ID:              id,
		Name:            name,
		Version:         "1.0.0",
		API:             "^1.0.0",
		Core:            ">=1.0.0 <2.0.0",
		Kind:            "extension",
		Entry:           "module.wasm",
		Publisher:       TestOnlyPublisher,
		License:         "Apache-2.0",
		Capabilities:    caps,
		Hooks:           hooks,
		Events:          []extensions.ManifestEvent{},
		Slots:           []extensions.ManifestSlot{},
		Dependencies:    map[string]string{},
	}
	raw, _ := json.Marshal(m)
	return buildSigned(raw, nil, BuildFaultWasm(faultKind), false)
}

func SampleDependent(id, depID, depRange string) Bundle {
	m := extensions.Manifest{
		ManifestVersion: 1,
		ID:              id,
		Name:            "依赖示例插件",
		Version:         "1.0.0",
		API:             "^1.0.0",
		Core:            ">=1.0.0 <2.0.0",
		Kind:            "extension",
		Entry:           "module.wasm",
		Publisher:       TestOnlyPublisher,
		License:         "Apache-2.0",
		Capabilities:    []string{"settings.read"},
		Hooks:           []extensions.ManifestHook{},
		Events:          []extensions.ManifestEvent{},
		Slots:           []extensions.ManifestSlot{},
		Dependencies:    map[string]string{depID: depRange},
	}
	raw, _ := json.Marshal(m)
	return buildSigned(raw, nil, BuildSampleWasm("v1"), false)
}
