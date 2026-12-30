# DS-Panel

[中文](README.md) | English

[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-344563)](LICENSE) [![Go 1.27](https://img.shields.io/badge/Go-1.27-007D9C?logo=go&logoColor=white)](go.mod) [![Vue 3](https://img.shields.io/badge/Vue-3-237A58?logo=vuedotjs&logoColor=white)](web/package.json) [![PostgreSQL 15+](https://img.shields.io/badge/PostgreSQL-15%2B-4169E1?logo=postgresql&logoColor=white)](deploy/README.md#数据库) [![CI](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/tag/SCIMIRTEAM/ds-panel?label=release)](https://github.com/SCIMIRTEAM/ds-panel/tags) [![Stars](https://img.shields.io/github/stars/SCIMIRTEAM/ds-panel)](https://github.com/SCIMIRTEAM/ds-panel/stargazers)

DS-Panel is a self-hosted panel for selling and managing cloud servers. It includes a customer portal, an administration interface, billing, service provisioning and support.

DS-Panel uses Go, an embedded Vue 3 frontend and PostgreSQL. The current stable release is [v0.1.0](CHANGELOG.md#010---2026-12-30).

- Products, quotes, orders and a double-entry balance ledger
- Service provisioning, renewal, suspension and termination
- Support tickets with private attachments, and scheduled announcements
- Roles, MFA and audit logs
- Signed WASM plugins, themes and a plugin marketplace
- Domain binding and automatic HTTPS (ACME issuance, custom certificates and primary domain redirect)
- One-click online upgrades (Ed25519 signature and SHA256 verification, encrypted backup, automatic rollback on health check failure)

![Admin overview](docs/screenshots/admin-overview.png)

## Quick start

### One-line install script (Linux)

Run on a Linux server (non-root users are elevated via sudo):

```sh
# With curl
bash <(curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)

# Or with wget
bash <(wget -qO- https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)
```

The Chinese-language interactive wizard lets you choose native (systemd/OpenRC) or Docker Compose, and a local or external PostgreSQL database, installing required dependencies automatically. Supported systems: Ubuntu 20.04+, Debian 11+, RHEL / CentOS Stream / Rocky / Alma / Fedora, openSUSE Leap, Arch, and Alpine (amd64 / arm64).

Native installs verify the GitHub Release archive with SHA256. When OpenSSL supports Ed25519, the installer also verifies the official checksum signature and stops if verification fails. If no release is available, it can fetch Go and Node.js and build from source. Pass `--no-source-fallback` to disable this fallback.

Point your domain’s A/AAAA records at the server’s public IP and allow TCP 80 and 443. Unattended installs require `--domain panel.example.com`. Run `ds-panel reissue-code` as root and open `http://<public-IP>/install` over a trusted network or [SSH tunnel](deploy/README.md#安装向导). The wizard verifies DNS and obtains a certificate before redirecting to `https://<domain>/login`.

### Manual build from source (alternative)

Requires Go 1.27, Node.js 24, npm and PostgreSQL 15+. Create an empty database as described in [Database](deploy/README.md#数据库).

```sh
git clone https://github.com/SCIMIRTEAM/ds-panel.git
cd ds-panel

(cd web && npm ci && npm run build)
go build -trimpath -o bin/ds-panel ./cmd/ds-panel

export DS_EXTERNAL_DB_ADDR=127.0.0.1:5432
export DS_EXTERNAL_DB_NAME=ds_panel
export DS_DATA_DIR="$HOME/.ds-panel/data"
export DS_KEY_FILE="$HOME/.ds-panel/keys/root.key"
./bin/ds-panel init
./bin/ds-panel serve --tls-mode auto
```

Allow the binary to bind ports 80 and 443. Open [http://127.0.0.1/install](http://127.0.0.1/install) and enter the one-time installation code printed by `init`. See [Installation and configuration](deploy/README.md) for Docker Compose and Windows, both of which are experimental.

## Architecture

```text
Browser → DS-Panel (Go)
            ├── Embedded Vue 3 app, HTTP API, background workers → PostgreSQL
            ├── Upstream adapters → Mock, Generic REST
            ├── Payment providers → Checkout, callbacks, refunds
            └── Plugin host → wazero (WASM)
```

Payments and provisioning are handled separately. The server records each financial transaction and its follow-up jobs together, and workers deliver those jobs to upstream providers.

## Screenshots

### Light

<table>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-home.png" width="100%" alt="Customer portal home"><br>Customer portal home</td>
<td width="50%" align="center"><img src="docs/screenshots/portal-catalog.png" width="100%" alt="Browse the catalog"><br>Browse the catalog</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-order.png" width="100%" alt="Confirm a quote before ordering"><br>Confirm a quote before ordering</td>
<td width="50%" align="center"><img src="docs/screenshots/portal-wallet.png" width="100%" alt="Check balances and billing history"><br>Check balances and billing history</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-tickets.png" width="100%" alt="Track support tickets"><br>Track support tickets</td>
<td width="50%" align="center"><img src="docs/screenshots/portal-announcements.png" width="100%" alt="Read site announcements"><br>Read site announcements</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/admin-tickets.png" width="100%" alt="Triage the support queue"><br>Triage the support queue</td>
<td width="50%" align="center"><img src="docs/screenshots/admin-plugins.png" width="100%" alt="Browse the plugin marketplace"><br>Browse the plugin marketplace</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/install-wizard.png" width="100%" alt="Environment checks"><br>Environment checks</td>
<td width="50%" align="center"><img src="docs/screenshots/login.png" width="100%" alt="Sign in to the site"><br>Sign in to the site</td>
</tr>
</table>

### Mobile

<table>
<tr>
<td width="33%" align="center"><img src="docs/screenshots/mobile-home.png" width="100%" alt="Customer home on mobile"><br>Customer home on mobile</td>
<td width="33%" align="center"><img src="docs/screenshots/mobile-catalog.png" width="100%" alt="Browse the catalog on mobile"><br>Browse the catalog on mobile</td>
<td width="33%" align="center"><img src="docs/screenshots/mobile-admin.png" width="100%" alt="Admin overview on mobile"><br>Admin overview on mobile</td>
</tr>
</table>

### Dark

<table>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-home-dark.png" width="100%" alt="Customer home"><br>Customer home</td>
<td width="50%" align="center"><img src="docs/screenshots/admin-overview-dark.png" width="100%" alt="Admin overview"><br>Admin overview</td>
</tr>
</table>

### Theme settings

<table>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/admin-themes.png" width="100%" alt="Configure site themes"><br>Light · Configure site themes</td>
<td width="50%" align="center"><img src="docs/screenshots/admin-themes-dark.png" width="100%" alt="Theme settings"><br>Dark · Theme settings</td>
</tr>
</table>



## Documentation

The guides below are written in Chinese.

| Document | Contents |
| --- | --- |
| [Installation and configuration](deploy/README.md) | Linux, Docker Compose, Windows, database and reverse proxy |
| [Operations](docs/ops/README.md) | Commands, monitoring and troubleshooting |
| [Upgrades](docs/ops/upgrade.md) | Online upgrades, database migrations and rollback |
| [Backup and restore](docs/ops/backup-restore.md) | Encrypted backups and isolated restore |
| [Plugins and themes](docs/PLUGINS.md) | Plugin API, hooks, themes and marketplace |
| [Upstream providers and payments](docs/INTEGRATIONS.md) | Adapter interfaces and REST protocol |
| [HTTP API](docs/API.md) | API used by the web interface |
| [Contributing](CONTRIBUTING.md) | Development setup, frontend and tests |
| [Security](SECURITY.md) | Reporting vulnerabilities |

## Roadmap

- Remove experimental status from Docker Compose and Windows deployments.

## License

[Apache License 2.0](LICENSE) · [NOTICE](NOTICE) · [Third-party licenses](THIRD_PARTY_LICENSES)

Independently distributed plugins and themes declare their own licenses.

## Star history

<a href="https://www.star-history.com/?repos=SCIMIRTEAM%2Fds-panel&amp;type=date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=SCIMIRTEAM/ds-panel&amp;type=date&amp;theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=SCIMIRTEAM/ds-panel&amp;type=date" />
    <img alt="DS-Panel Star History Chart" src="https://api.star-history.com/chart?repos=SCIMIRTEAM/ds-panel&amp;type=date" />
  </picture>
</a>

This chart will show data once the repository is public.
