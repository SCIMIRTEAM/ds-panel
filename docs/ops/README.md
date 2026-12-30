# Operations

- [Upgrades](upgrade.md)
- [Backup and restore](backup-restore.md)
- [Installation and configuration](../../deploy/README.md)

## Commands

| Command | Description |
| --- | --- |
| `ds-panel serve` | Start the server and background workers (default command) |
| `ds-panel init` | Initialize a new data directory and print a one-time installation code |
| `ds-panel reissue-code` | Issue a new installation code before installation completes |
| `ds-panel recover` | Recover an interrupted initial installation |
| `ds-panel migrate` | Apply pending database migrations |
| `ds-panel health` | Check local `/healthz` |
| `ds-panel backup` | Create an encrypted backup |
| `ds-panel restore` | Restore a backup into an isolated environment |

Run maintenance commands as the service user with the same data and key paths as the server. See [Server configuration](../../deploy/README.md#server-configuration) for flags.

Daily operation consists of checking readiness, backup age, queues and payment discrepancies. Back up regularly and always before an upgrade.

## Monitoring

| Endpoint | Description |
| --- | --- |
| `GET /healthz` | Liveness only |
| `GET /readyz` | Returns 200 when the site is installed, the database is available and the site is not paused after restore; otherwise 503 |
| `GET /metrics` | Prometheus metrics |

```sh
./bin/ds-panel health --listen 127.0.0.1:8080
curl -s http://127.0.0.1:8080/readyz

# Compose, from deploy/
docker compose ps
docker compose exec app ds-panel health
```

A 503 from `/readyz` reports one of these reasons:

| Reason | Action |
| --- | --- |
| `not_installed` | Complete the installation wizard |
| `database_unavailable` | Check the database and installation state |
| `restore_paused` | Finish [restoring the backup](backup-restore.md#resume-the-restored-site) |

Scrape `/metrics` with `Authorization: Bearer <token>`, where the token is the server's `METRICS_TOKEN`, or with a session that has `users.manage` or `owner.manage`. The default Compose file does not pass `METRICS_TOKEN`; add it to the `app` service environment if needed.

Main metrics:

| Metric | Meaning |
| --- | --- |
| `ds_panel_ready`, `ds_panel_db_up`, `ds_panel_restore_paused` | Service and database state |
| `ds_panel_outbox_backlog_count` | Queued or running background jobs |
| `ds_panel_upstream_pending_operations_count` | Pending upstream operations |
| `ds_panel_payment_suspense_count` | Payments awaiting reconciliation |
| `ds_panel_ledger_frozen` | Ledger frozen after a reconciliation mismatch |
| `ds_panel_last_backup_age_seconds` | Seconds since the last recorded backup |

See [internal/monitor/monitor.go](../../internal/monitor/monitor.go) for the full list. The admin overview at `/admin/overview` also shows pending orders, unresolved upstream operations and support tickets.

Do not log request bodies, authorization headers, installation codes or sensitive URLs, including on reverse proxies.

## Troubleshooting

Back up before making changes to an existing site. Do not delete installation markers, volumes or root keys to fix an error.

### Installation code expired or lost

Installation codes and installation sessions expire after 15 minutes. Reissue the code and reload the wizard:

```sh
# Native
./bin/ds-panel reissue-code --data "$HOME/.ds-panel/data" --key-file "$HOME/.ds-panel/keys/root.key"

# Compose, from deploy/
docker compose run --rm --no-deps setup reissue-code
```

Before `init`, the root page shows a component demo and `/install` does not accept codes. After installation, the installer is permanently disabled.

### Interrupted installation

`recover` needs access to the database. Use the same user and paths as the original installation.

```sh
./bin/ds-panel recover

# Compose, from deploy/
docker compose exec app ds-panel recover
```

### Database connection fails

- Check that the database address is an IP and port, and that the database name, roles and schema match the authorized target.
- Check PostgreSQL version (15+), UTF-8 encoding and connection limits.
- Check implicit permissions granted to `PUBLIC`. The runtime role must not have `CREATE` or `TEMP` privileges.
- For non-loopback databases, check the TLS certificate and CA.
- For Compose, check `docker compose ps` and `DS_PG_PORT`. Initial installation requires the `install.yml` overlay.

Installation errors do not expose database error details; check the PostgreSQL logs.

### Data directory is read-only or disk is full

Restore write access to the data directory, including `state/`. In Compose, the application root filesystem is read-only, `data` must be writable, and `keys` is read-only. Free disk space if less than 64 MiB remains.

### Port in use

Find the listening process with `ss -ltn`. To use different ports, set `DS_LISTEN` and `DS_PG_PORT` in `deploy/.env`, or change `--listen` for a native server. If DS-Panel is already installed, start the existing site instead of reinstalling it.

### Image build fails

Check Docker Engine, Compose v2, available disk space and access to package registries. `deploy/Dockerfile` builds from the repository root. To reuse an existing image, run `bash scripts/install.sh --skip-build`.

### Windows error 1053

Stop and disable the existing service, then register the same executable with the same data paths using scheduled-task mode:

```powershell
.\scripts\install.ps1 -ServiceMode Task -Source .\ds-panel.exe
```

Also check the data and key directory ACLs and the machine-level database environment variables.

### Diagnostic codes

| Code | Action |
| --- | --- |
| `DS-I301` | Check the root key, file permissions, canonical site URL, database connection and installation markers |
| `DS-I302` | An installation is pending; run `ds-panel recover` |
| `DS-I303` | The installation transaction rolled back; run `ds-panel reissue-code` |
| `DS-I304` | The installation completed; no reinstallation is needed |
| `DS-I305` | The target contains unknown data; authorize a separate empty database and reissue the code |

If installation markers do not match, [restore a consistent backup](backup-restore.md).
