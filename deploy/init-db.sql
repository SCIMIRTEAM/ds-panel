-- Runs only in a new PostgreSQL data directory. The app never sees the
-- database superuser credential. Only a non-superuser owns the empty schema.
BEGIN;
SET LOCAL log_statement = 'none';
SET LOCAL log_min_duration_statement = -1;
DO $accounts$
DECLARE
  migration text := btrim(pg_read_file('/run/db-auth/migration'), E'\n');
  runtime text := btrim(pg_read_file('/run/db-auth/runtime'), E'\n');
BEGIN
  IF migration !~ '^[0-9a-f]{64}$' OR runtime !~ '^[0-9a-f]{64}$' OR migration = runtime THEN
    RAISE EXCEPTION 'Invalid credential files';
  END IF;
  EXECUTE format('CREATE ROLE ds_migration LOGIN PASSWORD %L', migration);
  EXECUTE format('CREATE ROLE ds_runtime LOGIN PASSWORD %L', runtime);
EXCEPTION WHEN OTHERS THEN
  RAISE EXCEPTION 'Cannot provision application roles';
END;
$accounts$;
REVOKE CREATE, TEMPORARY ON DATABASE ds_panel FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA ds_panel AUTHORIZATION ds_migration;
COMMIT;
