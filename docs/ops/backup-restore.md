# Backup and restore

Backups contain the application schema, runtime grants, site state, private attachments and plugin files. The site root key is not included in the archive.

## Prerequisites

- Stop the application to prevent writes. Keep PostgreSQL running.
- Use `pg_dump` and `pg_restore` compatible with the database server.
- Store archives and credential files outside the data directory, accessible only to the operator.
- Keep a separate offline copy of the site root key and the archive decryption key or passphrase.

The Docker image does not include PostgreSQL client tools. For Compose, run `docker compose stop app` in `deploy/` and take the backup from a maintenance environment with access to the volumes. The default database address on the host is `127.0.0.1:55432`.

## Create a backup

```sh
./bin/ds-panel backup \
  --data "$HOME/.ds-panel/data" --root-key-file "$HOME/.ds-panel/keys/root.key" \
  --out /backup/site.dsp --passphrase-file /private/archive.pass \
  --db-addr 127.0.0.1:5432 --db-name ds_panel --db-schema ds_panel \
  --db-user ds_migration --db-password-file /private/source-migration \
  --db-runtime-user ds_runtime
```

Specify the database explicitly, including for sites installed with an external database. The command prints a summary of the archive.

Encryption options:

- `--passphrase-file` (`DS_BACKUP_PASSPHRASE_FILE`): file containing the archive passphrase.
- `--key-file` (`DS_BACKUP_KEY_FILE`): dedicated 32-byte backup key. For `backup` and `restore`, `--key-file` refers to the backup key, not the site root key.
- `--allow-unencrypted`: write or read an unencrypted archive.

Use either a passphrase file or a backup key.

## Restore into an isolated environment

Prepare a separate empty database and an empty data directory on an isolated host. Create a migration role and a restricted runtime role as described in [Database](../../deploy/README.md#database). The target schema defaults to the schema stored in the backup.

Copy the original site root key to the target path outside the data directory. If the target key file does not exist, restore generates a new key, which cannot decrypt existing stored credentials.

```sh
./bin/ds-panel restore --file /backup/site.dsp \
  --passphrase-file /private/archive.pass \
  --data /restore/data --target-key-file /restore/keys/root.key \
  --db-addr 127.0.0.1:5432 --db-name ds_restore \
  --db-user ds_migration --db-password-file /private/target-migration \
  --db-runtime-user ds_runtime --db-runtime-password-file /private/target-runtime
```

The original site URL is preserved unless `--origin` is set. For non-loopback databases, use TLS; `--db-tls-name`, `--db-ca-file` and `--db-sslmode` (`disable` or `verify-full`) are available for both backup and restore.

Restore checks the migrations, ledger, files and installation state. The restored site remains paused: workers, outbound jobs and payment callbacks are disabled, and `/readyz` returns 503.

## Resume the restored site

1. Compare accounts, balances, ledger entries, attachments, plugin versions and pending operations with the backup summary.
2. Reconcile payments, refunds and provisioning with external providers.
3. Before switching traffic, stop the old site.

```sh
./bin/ds-panel restore --resume --data /restore/data --site-key-file /restore/keys/root.key

./bin/ds-panel serve --data /restore/data --key-file /restore/keys/root.key
```

Check `/readyz` before reopening the site. Do not overwrite a live site that has newer transactions without reconciling those transactions first.

To recover an interrupted initial installation, use `ds-panel recover` instead; see [Troubleshooting](README.md#troubleshooting).
