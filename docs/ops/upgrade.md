# Upgrades

Starting the server does not run migrations. If the database schema is older than the server expects, the server enters maintenance mode until you run `ds-panel migrate`.

Check the [migrations](../../db/migrations/) between your version and the target version, and make sure installed plugins declare a compatible `core` version range. Upgrading the application does not upgrade PostgreSQL.

## Native installation

1. Stop the service.
2. [Create a backup](backup-restore.md).
3. Build or install the new binary. On Windows, rerun `scripts/install.ps1` with the new executable and the existing paths.
4. Run the migration as the original service user, using the original schema owner:

```sh
DS_DB_USER=ds_migration DS_DB_PASSWORD_FILE=/private/source-migration \
  ./bin/ds-panel migrate --data "$HOME/.ds-panel/data" --key-file "$HOME/.ds-panel/keys/root.key"
```

In PowerShell, set `DS_DB_USER` and `DS_DB_PASSWORD_FILE` in the current session and pass the same absolute paths.

5. Remove the migration credentials and start the service.

## Docker Compose

From `deploy/`, keep the existing project name, ports, volumes and site URL:

```sh
docker compose stop app
# Create a backup while the database is still running.
docker compose build app
docker compose -f docker-compose.yml -f install.yml run --rm --no-deps app migrate
docker compose up -d app
```

`install.yml` provides the migration credentials only to the one-off migration container. The final command starts the application with the runtime account.

## After upgrading

Check that `/healthz` and `/readyz` return 200. Sign in and review `/admin/overview` and `/admin/ledger`.

Migrations run in a single transaction under a local lock and a database advisory lock. Running `migrate` again does nothing once all migrations are applied.

## Failure and rollback

If migration fails, check the database permissions, disk space and [diagnostic codes](README.md#diagnostic-codes). Do not delete installation markers or run `init` again.

Roll back only the binary if the previous version supports the current schema. Otherwise, restore the pre-upgrade backup and use the matching previous binary. Reconcile any transactions made after the upgrade before restoring.
