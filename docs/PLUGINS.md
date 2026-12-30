# Plugins and themes

Plugins are signed ZIP packages containing a WASM module or a declarative theme. WASM plugins run in [wazero](https://wazero.io/) and can handle hooks and events, store private data and add UI slots.

The current server uses upstream adapters and payment providers compiled into the binary; see [Upstream providers and payments](INTEGRATIONS.md).

## Manifest

The ZIP root must contain `manifest.json`:

```json
{
  "manifestVersion": 1,
  "id": "org.example.audit",
  "name": "Order audit",
  "version": "1.0.0",
  "api": "^1.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "extension",
  "entry": "module.wasm",
  "publisher": "Example Publisher",
  "license": "Apache-2.0",
  "settings": {"path": "settings.schema.json", "version": 1},
  "capabilities": ["settings.read", "kv.own", "events.subscribe"],
  "hooks": [
    {"name": "order.beforeCreate", "handler": "beforeOrder", "priority": 10}
  ],
  "events": [
    {"type": "order.paid", "handler": "onOrderPaid"}
  ],
  "slots": [],
  "dependencies": {}
}
```

| Field | Description |
| --- | --- |
| `id` | Lowercase reverse-domain identifier |
| `version`, `api`, `core` | Plugin SemVer and compatible API and core version ranges |
| `kind` | `extension`, `theme`, `upstream` or `payment` |
| `entry` | `.wasm` file, or `theme.json` for a theme |
| `publisher`, `license` | Publisher matching the trusted key, and SPDX license |
| `settings` | Optional path to a settings schema and its version (integer ≥ 1) |
| `capabilities` | Requested permissions |
| `hooks`, `events` | Hook and event names mapped to handlers |
| `slots` | UI elements, up to 12 |
| `dependencies` | Map of plugin IDs to version ranges |

Unknown fields and duplicate JSON keys are rejected. Packages are limited to 10 MiB compressed, 20 MiB unpacked and 128 files. Absolute paths, path traversal and symbolic links are rejected.

Events require the `events.subscribe` capability; slots require `ui.slot`. The complete lists of allowed capabilities, hooks and events are in [internal/extensions/manifest.go](../internal/extensions/manifest.go).

## Signing and installation

Register the publisher's public key at `/admin/plugins`. Only administrators can add trusted keys. Production sites reject unsigned packages and keys marked as test keys.

Create an Ed25519 signature over the following UTF-8 lines, joined by newlines and without a trailing newline:

```text
ds-panel-plugin-v1
<id>
<version>
<publisher>
<keyId>
<lowercase hex SHA-256 of the ZIP>
<ZIP size in bytes>
```

Import the package through `/admin/plugins`, or send `POST /api/v1/admin/plugins/import` with `packageBase64` and an `envelope` containing `id`, `version`, `packageDigest`, `size`, `keyId`, `publisher`, `signature` and `revoked`. Public keys and signatures use standard Base64. See `extensions.SignPackage` in [internal/extensions/package.go](../internal/extensions/package.go).

### Generate sample packages

```sh
go run ./extensions/samples/cmd/mkbundle > /tmp/ds-panel-samples.json
```

The output contains test-only signed plugins and themes for demo sites. For themes, register `themeKey` with key ID `tide` and the `publisher` from the same output, and mark it as a test key. Then use `themeV1`, `themeV2` or `catalog` from that output.

## WASM ABI

Each invocation uses a fresh module instance. Export these symbols:

```text
memory
alloc(size: i32) -> i32
invoke(op_ptr: i32, op_len: i32, req_ptr: i32, req_len: i32) -> i64
```

The host writes the operation name and a JSON `CallEnvelope` ([sdk/v1/types.go](../sdk/v1/types.go)) into memory returned by `alloc`. Return a UTF-8 JSON response packed as an i64: the upper 32 bits are the pointer and the lower 32 bits are the length.

Import at most one host function:

```text
env.host_call(op_ptr: i32, op_len: i32, req_ptr: i32, req_len: i32, resp_ptr: i32, resp_cap: i32) -> i32
```

All values are 32-bit integers. A non-negative result is the number of response bytes written.

| Host operation | Capability | Request |
| --- | --- | --- |
| `settings.read` | `settings.read` | Non-secret settings are returned as JSON |
| `kv.get` | `kv.own` | `{"key":"name"}` |
| `kv.put` | `kv.own` | `{"key":"name","value":"text"}` |
| `kv.delete` | `kv.own` | `{"key":"name"}` |

The sandbox does not provide WASI, filesystem access or direct network access. The WASM `http.request` host operation is currently denied.

Negative host results:

| Code | Meaning |
| --- | --- |
| -1 | Denied |
| -2 | Host call limit exceeded |
| -3 | Invalid request |
| -4 | Storage quota exceeded |
| -5 | Response buffer too small |
| -6 | Forbidden during a synchronous hook |

Default limits per invocation: 32 MiB memory, 256 KiB response, 32 host calls and a 20-second timeout (shorter for some operations). Each plugin allows 2 concurrent invocations and stores up to 128 keys totaling 1 MiB. After 5 consecutive failures, the circuit breaker blocks calls for 60 seconds, except validation and health checks.

Effective permissions are the intersection of the permissions requested by the manifest, granted by the administrator for that version, and allowed for the current operation.

## Lifecycle

Importing a package only stores it after verification. Enabling it runs `validateSettings`, `healthCheck` and `onEnable`. Disabling it waits for running calls and invokes `onDisable`. Isolating a plugin blocks it immediately.

Upgrades save settings and private storage, run `migrateSettings` with `fromVersion`, `toVersion` and `values`, and require approval for additional permissions. A failed upgrade restores the previous version.

Lifecycle handlers return `{"ok":true}`; `migrateSettings` can also return updated `values`. See [internal/extensions/host.go](../internal/extensions/host.go) for timeout details.

A plugin cannot be disabled or uninstalled normally while active services, pending upstream operations or other plugins depend on it. Uninstalling keeps configuration history; private data is removed only if explicitly requested.

## Settings

The settings file uses a subset of JSON Schema 2020-12. The root must be an object with `"additionalProperties": false`. Supported features include `required`, `enum`, `const`, length and numeric limits, defaults, `if`/`then`/`else`, `dependentRequired` and local `$ref`. Remote references are not allowed.

- `x-ui` controls how the admin form renders a field.
- `x-secret: true` encrypts the value with AES-256-GCM. Secrets are never returned to the browser or through `settings.read`.

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "prefix": {"type": "string", "default": "order"},
    "token": {"type": "string", "x-secret": true}
  }
}
```

See [internal/extensions/schema.go](../internal/extensions/schema.go) for the supported schema.

## Hooks and events

Synchronous hooks run in ascending `priority` order, then by plugin ID. Each plugin has 100 ms and the whole chain has 300 ms. Hooks cannot write storage or access the network.

| Hooks | Response | On failure |
| --- | --- | --- |
| `order.beforeCreate`, `payment.beforeStart`, `service.beforeTerminate` | `{"allow":true}` | Blocks the operation |
| `catalog.decorate`, `service.decorate` | `{"tags":[{"label":"New"}]}` | Continues without the decoration |

Asynchronous events use the `EventEnvelope` defined in the SDK. Events are ordered per plugin and aggregate. Failed deliveries retry after 10 seconds, 1 minute, 5 minutes, 30 minutes and 2 hours, then become isolated. Administrators can replay them from `/admin/plugins` with the original `eventId`. Handlers should deduplicate by `eventId`.

## UI slots

Declare slots in the manifest. Example:

```json
{"slot":"portal.service.summary","view":"link","label":"View tickets","href":"/tickets"}
```

Locations: `portal.dashboard.cards`, `portal.service.summary`, `admin.order.sidebar` and `admin.plugin.settings`.

Every slot requires a plain-text `label`.

| View | Additional field |
| --- | --- |
| `badge` | none |
| `card`, `metric` | `value`: plain text |
| `link` | `href`: one of `/home`, `/shop`, `/orders`, `/services`, `/tickets`, `/wallet`, `/account` |
| `action` | `action`: `scroll-top` or `refresh` |

Slots receive no account or business data.

## Themes

Copy [extensions/samples/theme.json](../extensions/samples/theme.json) and package only `manifest.json` and `theme.json` at the ZIP root. Set `kind` to `theme` and `entry` to `theme.json`. Themes cannot declare hooks, events or settings, and can request only `ui.slot`.

- `light` and `dark` must define every color token in [web/theme/contract.json](../web/theme/contract.json), without the CSS `--` prefix. Use hexadecimal, RGB(A) or HSL(A) colors.
- The contract fixes the primary brand color, background and danger color, and defines minimum contrast ratios.
- Optional `layout` values are integer pixels: `radius-card` 18–30, `radius-control` 12–22, `space-md` 8–16, `space-lg` 12–20.
- Optional `mark` contains `path`, `fill` and `stroke`. The path uses a 24 × 24 coordinate system and space-separated absolute commands `M`, `L`, `H`, `V`, `Q`, `C` and `Z`.

Custom CSS, remote resources and SVG files are rejected.

Preview a theme in `/admin/plugins`, then enable it for the customer portal, the admin interface or both. Disabled or failed themes fall back to the built-in appearance. Users choose `system`, `light` or `dark` mode independently of the site theme.

## Marketplace

The marketplace is disabled by default. An administrator can enable a local signed catalog or a remote one. A remote catalog is fetched manually from an authorized endpoint:

- `/catalog.json`
- `/packages/<lowercase SHA-256>.zip`

The catalog is a JSON object with `keyId`, `entries` and `signature`, limited to 1 MiB and 256 entries.

Each entry combines the package signature envelope fields with `publishedAt` (RFC 3339), `name`, `kind`, `license`, `api`, `core`, `capabilities`, `changelog`, `dataDestination` and `disableImpact`. Explicitly include `revoked: false` when not revoked, and `[]` for empty capabilities.

- The publisher signs each package with `extensions.SigningPayload`.
- The catalog key signs `extensions.CatalogSigningPayload`: `ds-panel-market-v1`, a newline, the catalog `keyId`, a newline, and the JSON encoding of the entries in their original order.

Use [extensions/samples/market.go](../extensions/samples/market.go) and the types in [internal/extensions/market.go](../internal/extensions/market.go) to generate identical signed bytes. Register both the catalog key and publisher keys.

Installing from the marketplace verifies the package again and stages it; the administrator still grants permissions and enables it. Revoked versions cannot be installed, enabled or used for upgrades.
