<div align="center">

# DS-Panel

A self-hosted storefront and control panel for selling, provisioning and supporting cloud services.

[English](README.md) · [简体中文](README.zh-CN.md)

[![CI](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-007D9C?logo=go&logoColor=white)](go.mod)
[![Vue 3](https://img.shields.io/badge/Vue-3-237A58?logo=vuedotjs&logoColor=white)](web/package.json)
[![PostgreSQL 15+](https://img.shields.io/badge/PostgreSQL-15%2B-4169E1?logo=postgresql&logoColor=white)](deploy/README.md#原生数据库与反代)
[![Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-344563)](LICENSE)

![Admin overview](docs/screenshots/admin-overview.png)

[Features](#features) · [Screenshots](#screenshots) · [Quick start](#quick-start) · [Architecture](#architecture) · [Plugin development](#plugin-development) · [Documentation](#documentation) · [Roadmap](#roadmap)

</div>

> **v0.1.0-rc1 · Release candidate**
>
> The native Linux build and PostgreSQL tests have passed. Compose startup, execution on Windows hardware and end-to-end installer runs still need verification.

## Features

| Area | What you can do |
| --- | --- |
| Storefront | Publish products with billing cycles and lock in a quote before ordering. Later price changes leave existing orders intact. |
| Billing | Track balances in integer minor units, reconcile double-entry records and investigate late or duplicate payments. |
| Services | Provision, renew, suspend, resume and terminate instances. Check an uncertain upstream result before retrying. |
| Support | Work from a shared ticket queue with private attachments and internal notes. Schedule announcements by audience. |
| Administration | Manage roles, sessions, MFA and audit records. Preview themes and review plugin permissions before enabling them. |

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

## Quick start

Clone the repository, then choose **one** installation path for a fresh site. Run commands from the repository root unless indicated.

```sh
git clone https://github.com/SCIMIRTEAM/ds-panel.git
cd ds-panel
```

### Native Linux

Use Go 1.27, Node.js 24, npm and PostgreSQL 15+ (17 in CI). First prepare an empty UTF-8 database and separate migration and runtime roles using the [database setup guide](deploy/README.md#原生数据库与反代). The example authorizes a local database for the wizard’s external database option.

```sh
(cd web && npm ci && npm run build)
go build -trimpath -o bin/ds-panel ./cmd/ds-panel

export DS_EXTERNAL_DB_ADDR=127.0.0.1:5432
export DS_EXTERNAL_DB_NAME=ds_panel
export DS_DATA_DIR="$HOME/.ds-panel/data"
export DS_KEY_FILE="$HOME/.ds-panel/keys/root.key"
./bin/ds-panel init
./bin/ds-panel serve
```

Keep the server running. Reuse the same paths and service account on restart. Run only `serve` after installation.

### Linux · manual Docker Compose (experimental)

Use Docker Engine with Compose v2. Reserve loopback ports 8080 for the app and 55432 for PostgreSQL 17.

```sh
cd deploy
docker compose build app
docker compose run --rm --no-deps setup init
docker compose -f docker-compose.yml -f install.yml up -d db app
docker compose ps
```

### Linux · Compose installer (experimental)

With the same Docker prerequisites, the script checks ports, builds the image, initializes the volumes and starts both services.

```sh
bash scripts/install.sh
```

### Windows · PowerShell installer (experimental)

Use an elevated Windows PowerShell 5.1 session with the native build prerequisites above. This example uses the scheduled task mode. Configure the [database target](deploy/README.md#原生数据库与反代) in the task’s machine environment before startup.

```powershell
Push-Location web
npm ci
npm run build
Pop-Location
go build -trimpath -o ds-panel.exe ./cmd/ds-panel
.\scripts\install.ps1 -Source .\ds-panel.exe -ServiceMode Task
& 'C:\Program Files\DS-Panel\ds-panel.exe' init --data 'C:\ProgramData\DS-Panel\data' --key-file 'C:\ProgramData\DS-Panel\keys\root.key'
Start-ScheduledTask -TaskName 'DS-Panel'
```

### Finish in the browser

1. Open [the local wizard](http://127.0.0.1:8080/install) and enter the one-time code within 15 minutes. Keep terminal output private. See [expired codes](docs/ops/troubleshooting.md#安装码过期或丢失) for reissue steps. For a remote host, use an SSH tunnel or a [trusted HTTPS proxy](deploy/README.md#原生数据库与反代).
2. Check the environment, select the bundled database for Compose or the authorized target for native installs, then create the site and first administrator.
3. Choose **demo** for the mock upstream and demo checkout. The environment is fixed at installation. Live sales require separately validated payment and provisioning integrations.
4. After successful setup, **both Compose paths** must remove the installation mounts. Run this from `deploy/`.

```sh
docker compose up -d --force-recreate db app
```

## Architecture

DS-Panel is a modular Go monolith. One process serves the embedded Vue 3 application and same-origin API and runs background jobs. PostgreSQL holds orders, ledger entries, job leases and the event outbox. Private attachments stay on disk.

```text
Browser ── HTTP(S) ── DS-Panel (Go)
                      ├── Vue 3 + API + workers ── PostgreSQL
                      ├── Upstream interface ───── Mock / Generic REST
                      ├── Payment interface ────── Checkout / Query / Refund
                      └── Plugin host ──────────── wazero (WASM)
```

The [payment plugin contract](internal/payments/contract.go) covers checkout, callback verification, queries and refunds. The [upstream interface](internal/upstream/contract.go) has Mock and generic REST adapters. The core records payments independently of provisioning. The host verifies Ed25519 signatures and restricts WASM plugins to granted capabilities. Themes are declarative.

## Plugin development

Start with the [v1 SDK](sdk/v1/types.go), [sample bundles](extensions/samples/) and [theme example](extensions/samples/theme.json). Review the [host and sandbox](deploy/README.md#插件宿主信任根与-webassembly-沙箱) before granting capabilities. The [bundle generator](extensions/samples/cmd/mkbundle/) is for local tests only.

## Documentation

- [Deployment and API guide](deploy/README.md) · [Frontend](web/README.md)
- [Operations](docs/ops/README.md) · [Upgrades](docs/ops/upgrade.md) · [Backup and restore](docs/ops/backup-restore.md)
- [Monitoring](docs/ops/monitoring.md) · [Troubleshooting](docs/ops/troubleshooting.md) · [Design history](docs/PLAN.md)

## Roadmap

- **Implemented in rc1** · Browser installation, ordering, billing, service operations, support, signed extensions, migrations and isolated restore.
- **Before stable release** · Verify fresh Compose and Windows installations, run both installers end to end and complete upgrade and recovery drills against the [acceptance plan](docs/PLAN.md#11-分阶段开发计划与验收).

## Contributing

See the [contribution guide](CONTRIBUTING.md) for local tests, commit conventions and DCO sign-off.

## Security

Report vulnerabilities privately using the [security policy](SECURITY.md). Omit credentials and customer data.

## License

[Apache License 2.0](LICENSE) · [NOTICE](NOTICE) · [Third-party licenses](THIRD_PARTY_LICENSES)
