package extensions

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
)

const planSection13Manifest = `{
  "manifestVersion": 1,
  "id": "org.dspanel.rest",
  "name": "通用 REST 上游",
  "version": "1.0.0",
  "api": ">=1.0.0 <2.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "upstream",
  "entry": "module.wasm",
  "publisher": "DS-Panel",
  "license": "Apache-2.0",
  "settings": {
    "path": "settings.schema.json",
    "version": 1
  },
  "capabilities": [
    "upstream.lifecycle",
    "http.request",
    "credential.attach"
  ],
  "hooks": [],
  "events": [
    {
      "type": "service.provisioned",
      "handler": "onServiceProvisioned"
    }
  ],
  "slots": [],
  "dependencies": {}
}`

const planSection13Schema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "required": ["endpointId", "credentialRef", "timeoutSeconds", "syncMinutes", "regionMode"],
  "properties": {
    "endpointId": {
      "type": "string",
      "minLength": 1,
      "x-ui": {
        "widget": "authorized-endpoint"
      }
    },
    "credentialRef": {
      "type": "string",
      "minLength": 1,
      "x-secret": true,
      "x-ui": {
        "widget": "secret"
      }
    },
    "timeoutSeconds": {
      "type": "integer",
      "minimum": 2,
      "maximum": 15,
      "default": 8
    },
    "syncMinutes": {
      "type": "integer",
      "minimum": 5,
      "maximum": 1440,
      "default": 15
    },
    "regionMode": {
      "enum": ["fixed", "mapped"],
      "default": "mapped"
    },
    "regionCode": {
      "type": "string",
      "minLength": 1,
      "maxLength": 32
    }
  },
  "if": {
    "properties": {
      "regionMode": {
        "const": "fixed"
      }
    }
  },
  "then": {
    "required": ["regionCode"]
  }
}`

func buildZip(t *testing.T, entries map[string][]byte, extra ...func(*zip.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for _, fn := range extra {
		fn(zw)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestManifestAndSchemaFromPlanSection13(t *testing.T) {
	// PLAN Section 13 manifest declares events without events.subscribe; verify
	// our validator catches that and accepts it once events.subscribe is present.
	if _, err := ParseManifest([]byte(planSection13Manifest)); err == nil {
		t.Fatal("expected missing events.subscribe error")
	}
	withCap := strings.Replace(planSection13Manifest, `"credential.attach"`, `"credential.attach", "events.subscribe"`, 1)
	m, err := ParseManifest([]byte(withCap))
	if err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	if m.ID != "org.dspanel.rest" || m.Version != "1.0.0" {
		t.Fatalf("unexpected manifest: %+v", m)
	}

	// Duplicate JSON key must be rejected.
	dup := `{"manifestVersion":1,"manifestVersion":1,"id":"org.dspanel.a"}`
	if _, err := ParseManifest([]byte(dup)); err == nil {
		t.Fatal("duplicate manifest key accepted")
	}

	// Validate PLAN Section 13 settings.schema.json verbatim!
	schema, err := ValidateSettingsSchema([]byte(planSection13Schema))
	if err != nil {
		t.Fatalf("Section 13 schema rejected: %v", err)
	}
	endpoints := map[string]bool{"ep-1": true}

	// Missing regionCode when regionMode=fixed must fail (if/then).
	if _, _, _, err := ValidateSettingsValues(schema, map[string]any{
		"endpointId": "ep-1", "credentialRef": "top-secret-token", "regionMode": "fixed",
	}, nil, endpoints); err == nil {
		t.Fatal("if/then required regionCode was not enforced")
	}

	// Unauthorized endpoint must fail.
	if _, _, _, err := ValidateSettingsValues(schema, map[string]any{
		"endpointId": "evil-ep", "credentialRef": "top-secret-token", "regionMode": "mapped",
	}, nil, endpoints); err == nil {
		t.Fatal("unauthorized endpoint accepted")
	}

	// Valid settings separate x-secret plaintext and apply defaults.
	clean, newSec, keptSec, err := ValidateSettingsValues(schema, map[string]any{
		"endpointId": "ep-1", "credentialRef": "secret-val-1", "regionMode": "fixed", "regionCode": "ap-1",
	}, nil, endpoints)
	if err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if clean["timeoutSeconds"] != int64(8) || clean["syncMinutes"] != int64(15) {
		t.Fatalf("defaults not applied: %+v", clean)
	}
	if _, leaked := clean["credentialRef"]; leaked {
		t.Fatal("x-secret plaintext leaked into clean values")
	}
	if newSec["credentialRef"] != "secret-val-1" || len(keptSec) != 0 {
		t.Fatalf("unexpected secret extraction: %+v %+v", newSec, keptSec)
	}

	// Blank x-secret on update retains existing secret reference.
	_, newSec2, keptSec2, err := ValidateSettingsValues(schema, map[string]any{
		"endpointId": "ep-1", "credentialRef": "", "regionMode": "mapped",
	}, map[string]SecretMeta{"credentialRef": {SecretID: "sec-1", RotatedAt: "2026-01-01T00:00:00Z"}}, endpoints)
	if err != nil {
		t.Fatalf("blank secret preservation failed: %v", err)
	}
	if len(newSec2) != 0 || keptSec2["credentialRef"].SecretID != "sec-1" {
		t.Fatalf("existing secret not preserved: %+v %+v", newSec2, keptSec2)
	}

	// Conflict diff must never expose secret plaintext.
	diffs := DiffSettings(schema, clean, map[string]any{"endpointId": "ep-1", "timeoutSeconds": int64(12)}, map[string]string{"credentialRef": "super-secret-new"})
	for _, d := range diffs {
		if d.Field == "credentialRef" {
			if !d.Secret || !d.Changed || d.Current != nil || d.Next != nil {
				t.Fatalf("secret diff leaked or malformed: %+v", d)
			}
		}
	}

	// Remote $ref forbidden; local $defs allowed.
	remoteRef := `{"type":"object","additionalProperties":false,"properties":{"a":{"$ref":"https://example.invalid/s.json"}}}`
	if _, err := ValidateSettingsSchema([]byte(remoteRef)); err == nil {
		t.Fatal("remote $ref accepted")
	}
	localRef := `{"type":"object","additionalProperties":false,"$defs":{"code":{"type":"string","minLength":2}},"properties":{"a":{"$ref":"#/$defs/code"}}}`
	ls, err := ValidateSettingsSchema([]byte(localRef))
	if err != nil {
		t.Fatalf("local $ref rejected: %v", err)
	}
	if _, _, _, err := ValidateSettingsValues(ls, map[string]any{"a": "x"}, nil, nil); err == nil {
		t.Fatal("local $ref minLength not enforced")
	}
}

func TestPackageSecurityAndSignatures(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	validManifest := strings.Replace(planSection13Manifest, `"credential.attach"`, `"credential.attach", "events.subscribe"`, 1)
	m, err := ParseManifest([]byte(validManifest))
	if err != nil {
		t.Fatal(err)
	}
	goodZip := buildZip(t, map[string][]byte{
		"manifest.json":        []byte(validManifest),
		"settings.schema.json": []byte(planSection13Schema),
		"module.wasm":          wasmMagic,
	})
	env := SignPackage(goodZip, m, "key-1", priv)

	prodKey := func(id string) (TrustedKey, bool, error) {
		if id != "key-1" {
			return TrustedKey{}, false, nil
		}
		return TrustedKey{KeyID: "key-1", Publisher: "DS-Panel", PublicKey: pub, Status: "active", IsTestKey: false}, true, nil
	}
	testKey := func(id string) (TrustedKey, bool, error) {
		return TrustedKey{KeyID: "key-1", Publisher: "DS-Panel", PublicKey: pub, Status: "active", IsTestKey: true}, true, nil
	}
	revokedKey := func(id string) (TrustedKey, bool, error) {
		return TrustedKey{KeyID: "key-1", Publisher: "DS-Panel", PublicKey: pub, Status: "revoked"}, true, nil
	}

	if _, err := InspectPackage(goodZip, &env, "production", prodKey); err != nil {
		t.Fatalf("valid signed package rejected: %v", err)
	}
	// Production must reject unsigned and test keys.
	if _, err := InspectPackage(goodZip, nil, "production", prodKey); !errors.Is(err, ErrSignatureRequired) {
		t.Fatalf("expected ErrSignatureRequired, got %v", err)
	}
	if _, err := InspectPackage(goodZip, &env, "production", testKey); !errors.Is(err, ErrTestKeyForbidden) {
		t.Fatalf("expected ErrTestKeyForbidden in production, got %v", err)
	}
	if _, err := InspectPackage(goodZip, &env, "demo", testKey); err != nil {
		t.Fatalf("demo rejected registered test key: %v", err)
	}
	if _, err := InspectPackage(goodZip, &env, "production", revokedKey); !errors.Is(err, ErrUntrustedKey) {
		t.Fatalf("expected ErrUntrustedKey for revoked key, got %v", err)
	}

	// Tampered signature must fail.
	badEnv := env
	badEnv.Signature = "AAAA"
	if _, err := InspectPackage(goodZip, &badEnv, "production", prodKey); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Reject traversal, absolute path, duplicate path, and symlink!
	for name, z := range map[string][]byte{
		"traversal": buildZip(t, map[string][]byte{"../evil.wasm": wasmMagic, "manifest.json": []byte(validManifest)}),
		"absolute":  buildZip(t, map[string][]byte{"/etc/passwd": []byte("x"), "manifest.json": []byte(validManifest)}),
		"duplicate": buildZip(t, map[string][]byte{"manifest.json": []byte(validManifest), "module.wasm": wasmMagic}, func(zw *zip.Writer) {
			w, _ := zw.Create("Module.wasm")
			w.Write(wasmMagic)
		}),
		"symlink": buildZip(t, map[string][]byte{"manifest.json": []byte(validManifest), "module.wasm": wasmMagic}, func(zw *zip.Writer) {
			h := &zip.FileHeader{Name: "link"}
			h.SetMode(os.ModeSymlink | 0o777)
			w, _ := zw.CreateHeader(h)
			w.Write([]byte("/etc/passwd"))
		}),
	} {
		e := SignPackage(z, m, "key-1", priv)
		if _, err := InspectPackage(z, &e, "demo", testKey); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("zip attack %s was not rejected: %v", name, err)
		}
	}
}

func TestSemverAndDependencyResolution(t *testing.T) {
	a := Manifest{ID: "org.dspanel.a", Version: "1.2.0", Dependencies: map[string]string{"org.dspanel.b": "^1.0.0"}}
	b := Manifest{ID: "org.dspanel.b", Version: "1.1.0", Dependencies: map[string]string{"org.dspanel.c": ">=1.0.0 <2.0.0"}}
	c := Manifest{ID: "org.dspanel.c", Version: "1.5.0", Dependencies: map[string]string{}}

	order, err := ResolveInstallOrder(a, map[string]Manifest{b.ID: b, c.ID: c})
	if err != nil {
		t.Fatalf("valid dependency chain failed: %v", err)
	}
	if strings.Join(order, ",") != "org.dspanel.c,org.dspanel.b,org.dspanel.a" {
		t.Fatalf("wrong install order: %v", order)
	}

	// Missing dependency.
	if _, err := ResolveInstallOrder(a, map[string]Manifest{b.ID: b}); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("expected ErrMissingDependency, got %v", err)
	}

	// Version conflict.
	cBad := c
	cBad.Version = "2.0.0"
	if _, err := ResolveInstallOrder(a, map[string]Manifest{b.ID: b, cBad.ID: cBad}); !errors.Is(err, ErrIncompatibleRange) {
		t.Fatalf("expected ErrIncompatibleRange, got %v", err)
	}

	// Circular dependency.
	cCycle := c
	cCycle.Dependencies = map[string]string{"org.dspanel.a": "^1.0.0"}
	if _, err := ResolveInstallOrder(a, map[string]Manifest{b.ID: b, cCycle.ID: cCycle}); !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle, got %v", err)
	}
}
