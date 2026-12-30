# Installation and configuration

DS-Panel runs as a single process per site. Each site needs its own empty database, data directory and root key. Choose the canonical site URL before installation.

Docker Compose and native Windows deployment are experimental.

## Native Linux

Requirements: Go 1.27, Node.js 24 with npm, and PostgreSQL 15 or later. Prepare the database as described in [Database](#database), then build from the repository root:

```sh
(cd web && npm ci && npm run build)
go build -trimpath -o bin/ds-panel ./cmd/ds-panel
```

Initialize and start as the same service user:

```sh
export DS_EXTERNAL_DB_ADDR=127.0.0.1:5432
export DS_EXTERNAL_DB_NAME=ds_panel
export DS_DATA_DIR="$HOME/.ds-panel/data"
export DS_KEY_FILE="$HOME/.ds-panel/keys/root.key"
./bin/ds-panel init
./bin/ds-panel serve
```

`init` requires a new or empty data directory and an unused key path. It prints a one-time installation code. Run only `serve` on subsequent starts. In the wizard, select the external database.

Keep the root key outside the data directory and any static files. On Linux, use file mode 0600 or 0400; on Windows, use an ACL limited to the service account and administrators. The data directory must be writable. Less than 1 GiB of free space produces a warning; less than 64 MiB blocks installation.

## Docker Compose

Requires Docker Engine and Compose v2 on Linux. The application uses host networking and listens only on loopback by default.

From the repository root, in an interactive terminal:

```sh
bash scripts/install.sh
```

| Option | Default | Description |
| --- | --- | --- |
| `--app-port PORT` | `8080` | Application port |
| `--pg-port PORT` | `55432` | PostgreSQL port on the host |
| `--deploy-dir DIR` | local `deploy/` | Use an existing deployment directory |
| `--work-dir DIR` | `./ds-panel` | Directory for downloaded source |
| `--skip-build` | off | Reuse an existing `ds-panel:local` image; fail if absent |
| `-h`, `--help` | | Show help |

The script reuses an existing `ds-panel:local` image and refuses to initialize an existing site. It does not install system packages. For custom ports, copy `deploy/.env.example` to `deploy/.env` and set `DS_LISTEN` and `DS_PG_PORT` before running the script, so later Compose commands use the same ports.

Without a local checkout, the script can download source using `DS_PANEL_REPO` and `DS_PANEL_REF` (default `main`), or a tar.gz from `DS_PANEL_ARCHIVE_URL`, optionally verified with `DS_PANEL_ARCHIVE_SHA256`.

### Manual Compose installation

As an alternative to the script, run from `deploy/`:

```sh
docker compose build app
docker compose run --rm --no-deps setup init
docker compose -f docker-compose.yml -f install.yml up -d db app
```

The setup container runs without network access or logging. Do not redirect its output. Select the bundled database in the wizard.

### After installation

In `deploy/`, recreate the services without the installation overlay to remove the installation credentials:

```sh
docker compose up -d --force-recreate db app
```

Start the site afterwards with `docker compose up -d db app`.

| Volume | Contents |
| --- | --- |
| `data` | Site state, attachments and plugin files |
| `keys` | Site root key, mounted read-only |
| `pgdata` | PostgreSQL 17 data |
| `db-auth` | Migration and runtime database credentials |
| `db-admin` | PostgreSQL administrator credential; not mounted into the application |

`init-db.sql` creates the database roles only when `pgdata` is first created.

## Native Windows

Windows PowerShell 5.1 or later is required. Build the frontend, compile the server, and run the installer in an elevated PowerShell session:

```powershell
Push-Location web
npm ci
npm run build
Pop-Location
go build -trimpath -o ds-panel.exe ./cmd/ds-panel

[Environment]::SetEnvironmentVariable("DS_EXTERNAL_DB_ADDR", "127.0.0.1:5432", "Machine")
[Environment]::SetEnvironmentVariable("DS_EXTERNAL_DB_NAME", "ds_panel", "Machine")

.\scripts\install.ps1 -Source .\ds-panel.exe -ServiceMode Task
& 'C:\Program Files\DS-Panel\ds-panel.exe' init --data 'C:\ProgramData\DS-Panel\data' --key-file 'C:\ProgramData\DS-Panel\keys\root.key'
Start-ScheduledTask -TaskName 'DS-Panel'
```

| Parameter | Default | Description |
| --- | --- | --- |
| `-Source` | | Path to a built `ds-panel.exe` |
| `-DownloadUrl`, `-Sha256` | | Download a binary instead of using `-Source` |
| `-InstallDir` | `C:\Program Files\DS-Panel` | Binary location |
| `-DataDir` | `C:\ProgramData\DS-Panel\data` | Data directory |
| `-KeyDir`, `-KeyFile` | `C:\ProgramData\DS-Panel\keys\root.key` | Root key location |
| `-ServiceMode` | `Service` | `Service` or `Task` (scheduled task) |
| `-ServiceName` | `DS-Panel` | Service or task name |
| `-ServiceAccount` | `NT AUTHORITY\LocalService` | Can also be `NT AUTHORITY\NetworkService` or `NT AUTHORITY\LocalSystem` |
| `-Listen` | `127.0.0.1:8080` | Listen address |
| `-Origin`, `-TrustedProxy` | | Canonical URL and trusted proxy |
| `-SkipService` | off | Install files without registering a service |
| `-Start` | off | Start after installation |

The script does not create a database or overwrite existing site data. Make sure the system clock is synchronized.

## Installation wizard

Open [http://127.0.0.1:8080/install](http://127.0.0.1:8080/install) and enter the installation code. The code and the installation session each expire after 15 minutes.

1. Run the environment checks.
2. Configure the database.
3. Set the site name, currency and environment, and create the first administrator.
4. Confirm, then sign in at `/login`.

Choose `demo` to use the mock upstream and demo payments. Choose `production` for a live site. The environment cannot be changed after installation. A production site needs a [generic REST upstream](../docs/INTEGRATIONS.md#generic-rest) or a custom adapter.

After a successful installation, `/install` and the installation API are closed. Public registration is disabled by default.

For a remote host, forward the application port over SSH and use the same port in the browser:

```sh
ssh -N -L 8080:127.0.0.1:8080 user@server.example.invalid
```

## Database

Create an empty UTF-8 PostgreSQL database and two separate login roles: one for migrations and one for runtime. Role and schema names use lowercase letters, digits and underscores, and cannot start with a digit. The database must allow at least two concurrent connections.

The migration role must own the empty schema or be able to create it. The runtime role must not own objects, have administrative privileges or role memberships, or have `CREATE` or `TEMP` privileges. Installation grants the runtime role its table permissions.

As a database administrator, connected to the target database:

```sql
REVOKE CREATE, TEMPORARY ON DATABASE ds_panel FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA ds_panel AUTHORIZATION ds_migration;
```

DS-Panel connects only to database targets authorized by the server environment.

| Variable | Description |
| --- | --- |
| `DS_EXTERNAL_DB_ADDR`, `DS_EXTERNAL_DB_NAME` | External database: IP and port, and database name. Set both. The administrator enters both sets of credentials in the wizard. |
| `DS_EXTERNAL_DB_HOST` | Hostname or certificate name entered for the external database. The connection still uses the fixed IP. |
| `DS_DB_ADDR` | Managed database IP and port, for example `127.0.0.1:5432`. Hostnames and connection strings are not accepted. |
| `DS_DB_NAME` | Managed database name |
| `DS_DB_USER`, `DS_DB_PASSWORD_FILE` | Migration user and a private file containing one line with its password. Also used by `migrate`. |
| `DS_DB_SCHEMA` | Schema name, default `ds_panel` |
| `DS_DB_RUNTIME_USER`, `DS_DB_RUNTIME_PASSWORD_FILE` | Runtime user and its private password file |
| `DS_DB_TLS_NAME`, `DS_DB_CA_FILE` | Certificate name and optional PEM CA file |

Non-loopback connections require TLS with `verify-full`. In the external-database wizard, you can upload a PEM CA certificate of up to 64 KiB.

After installation, the application reads the runtime connection from encrypted site state. Remove the installation database variables and credential files from the running service.

## Server configuration

| Variable | Flag | Default |
| --- | --- | --- |
| `DS_DATA_DIR` | `--data` | `data` |
| `DS_KEY_FILE` | `--key-file` | `secrets/root.key` |
| `DS_LISTEN` | `--listen` | `127.0.0.1:8080` |
| `DS_ORIGIN` | `--origin` | HTTP origin derived from the listen address |
| `DS_TRUSTED_PROXY` | `--trusted-proxy` | none |
| `DS_DEMO_TOPUP` | | disabled; set to `true` to allow top-ups on a `demo` site |
| `METRICS_TOKEN` | | none; bearer token for `/metrics` |

Use absolute paths when running under a service manager. Compose reads its configuration from `deploy/.env`; see [`.env.example`](.env.example). The default Compose file does not pass `METRICS_TOKEN` to the application.

### Reverse proxy

Terminate TLS on a reverse proxy and set:

```sh
export DS_ORIGIN=https://panel.example.invalid
export DS_TRUSTED_PROXY=127.0.0.1
```

`DS_TRUSTED_PROXY` accepts an IP or a narrow CIDR. The proxy must set `Host` to the public hostname and `X-Forwarded-Proto` to `https`, and preserve the browser's `Origin` header. Keep the application and database ports inaccessible from the internet. Do not log request bodies, cookies or tokens.
