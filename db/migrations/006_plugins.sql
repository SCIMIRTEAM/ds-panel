ALTER TABLE upstream_accounts DROP CONSTRAINT upstream_accounts_plugin_check,
  ADD CONSTRAINT upstream_accounts_plugin_check CHECK (
    plugin_id IN ('placeholder','mock')
    OR plugin_id ~ '^[a-z][a-z0-9-]{0,31}(\.[a-z][a-z0-9-]{0,31}){1,6}$'
  );

CREATE TABLE trusted_keys (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  key_id text UNIQUE NOT NULL CHECK (key_id ~ '^[a-zA-Z0-9._:-]{1,64}$'),
  publisher text NOT NULL CHECK (char_length(publisher) BETWEEN 1 AND 96),
  public_key bytea NOT NULL CHECK (octet_length(public_key)=32),
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','revoked')),
  is_test_key boolean NOT NULL DEFAULT false,
  note text NOT NULL DEFAULT '' CHECK (char_length(note)<=256),
  added_by uuid REFERENCES users,
  revoked_at timestamptz,
  revoked_by uuid REFERENCES users,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  CHECK ((status='revoked')=(revoked_at IS NOT NULL))
);

CREATE FUNCTION guard_trusted_key() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.is_test_key AND NOT EXISTS (
   SELECT FROM installation WHERE singleton AND environment='demo'
 ) THEN
   RAISE EXCEPTION 'test trust keys forbidden in production' USING ERRCODE='23514';
 END IF;
 IF TG_OP='UPDATE' THEN
   IF NEW.id IS DISTINCT FROM OLD.id
     OR NEW.key_id IS DISTINCT FROM OLD.key_id
     OR NEW.publisher IS DISTINCT FROM OLD.publisher
     OR NEW.public_key IS DISTINCT FROM OLD.public_key
     OR NEW.is_test_key IS DISTINCT FROM OLD.is_test_key
     OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
     RAISE EXCEPTION 'immutable trust key identity' USING ERRCODE='23514';
   END IF;
   IF OLD.status='revoked' AND NEW.status<>'revoked' THEN
     RAISE EXCEPTION 'revoked trust key cannot be reactivated' USING ERRCODE='23514';
   END IF;
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_trusted_keys BEFORE INSERT OR UPDATE ON trusted_keys
  FOR EACH ROW EXECUTE FUNCTION guard_trusted_key();
CREATE TRIGGER no_delete_trusted_keys BEFORE DELETE OR TRUNCATE ON trusted_keys
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

CREATE TABLE authorized_endpoints (
  id text PRIMARY KEY CHECK (id ~ '^[a-zA-Z0-9._:-]{1,64}$'),
  name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 96),
  base_url text NOT NULL CHECK (base_url ~ '^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?(/.*)?$'),
  status text NOT NULL DEFAULT 'enabled' CHECK (status IN ('enabled','disabled')),
  created_by uuid REFERENCES users,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE plugins (
  plugin_id text PRIMARY KEY CHECK (plugin_id ~ '^[a-z][a-z0-9-]{0,31}(\.[a-z][a-z0-9-]{0,31}){1,6}$'),
  name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 96),
  kind text NOT NULL CHECK (kind IN ('upstream','payment','theme','extension')),
  publisher text NOT NULL CHECK (char_length(publisher) BETWEEN 1 AND 96),
  license text NOT NULL CHECK (char_length(license) BETWEEN 1 AND 64),
  active_version text,
  state text NOT NULL DEFAULT 'installed'
    CHECK (state IN ('installed','enabled','draining','disabled','isolated','uninstalled')),
  in_flight integer NOT NULL DEFAULT 0 CHECK (in_flight>=0),
  consecutive_failures integer NOT NULL DEFAULT 0 CHECK (consecutive_failures>=0),
  circuit_open_until timestamptz,
  last_error text NOT NULL DEFAULT '',
  last_error_at timestamptz,
  last_duration_ms integer NOT NULL DEFAULT 0 CHECK (last_duration_ms>=0),
  version bigint NOT NULL DEFAULT 1 CHECK (version>0),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE plugin_versions (
  plugin_id text NOT NULL REFERENCES plugins,
  version text NOT NULL CHECK (char_length(version) BETWEEN 1 AND 64),
  digest text NOT NULL CHECK (digest ~ '^[a-f0-9]{64}$'),
  manifest jsonb NOT NULL CHECK (jsonb_typeof(manifest)='object'),
  settings_schema jsonb CHECK (settings_schema IS NULL OR jsonb_typeof(settings_schema)='object'),
  settings_version integer NOT NULL DEFAULT 0 CHECK (settings_version>=0),
  key_id text REFERENCES trusted_keys(key_id),
  signature_verified boolean NOT NULL DEFAULT false,
  package_size integer NOT NULL CHECK (package_size>0),
  storage_path text NOT NULL CHECK (char_length(storage_path) BETWEEN 1 AND 256),
  entry_path text NOT NULL CHECK (char_length(entry_path) BETWEEN 1 AND 128),
  installed_by uuid REFERENCES users,
  installed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  removed_at timestamptz,
  PRIMARY KEY(plugin_id,version)
);

CREATE FUNCTION guard_plugin_version() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.plugin_id IS DISTINCT FROM OLD.plugin_id
   OR NEW.version IS DISTINCT FROM OLD.version
   OR NEW.digest IS DISTINCT FROM OLD.digest
   OR NEW.manifest IS DISTINCT FROM OLD.manifest
   OR NEW.settings_schema IS DISTINCT FROM OLD.settings_schema
   OR NEW.settings_version IS DISTINCT FROM OLD.settings_version
   OR NEW.key_id IS DISTINCT FROM OLD.key_id
   OR NEW.signature_verified IS DISTINCT FROM OLD.signature_verified
   OR NEW.package_size IS DISTINCT FROM OLD.package_size
   OR NEW.storage_path IS DISTINCT FROM OLD.storage_path
   OR NEW.entry_path IS DISTINCT FROM OLD.entry_path
   OR NEW.installed_by IS DISTINCT FROM OLD.installed_by
   OR NEW.installed_at IS DISTINCT FROM OLD.installed_at THEN
   RAISE EXCEPTION 'immutable plugin version record' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_plugin_versions BEFORE UPDATE ON plugin_versions
  FOR EACH ROW EXECUTE FUNCTION guard_plugin_version();
CREATE TRIGGER no_delete_plugin_versions BEFORE DELETE OR TRUNCATE ON plugin_versions
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

ALTER TABLE plugins ADD FOREIGN KEY(plugin_id,active_version) REFERENCES plugin_versions(plugin_id,version);

CREATE TABLE plugin_grants (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  plugin_id text NOT NULL,
  version text NOT NULL,
  capability text NOT NULL CHECK (capability IN (
    'upstream.lifecycle','http.request','credential.attach',
    'settings.read','kv.own','events.subscribe','ui.slot',
    'payment.checkout','payment.verify','payment.refund'
  )),
  scope text NOT NULL DEFAULT 'site' CHECK (char_length(scope) BETWEEN 1 AND 128),
  granted_by uuid NOT NULL REFERENCES users,
  granted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  revoked_at timestamptz,
  revoked_by uuid REFERENCES users,
  FOREIGN KEY(plugin_id,version) REFERENCES plugin_versions(plugin_id,version)
);
CREATE UNIQUE INDEX plugin_grants_active ON plugin_grants(plugin_id,version,capability,scope)
  WHERE revoked_at IS NULL;
CREATE INDEX plugin_grants_by_plugin ON plugin_grants(plugin_id,version,granted_at DESC);

CREATE TABLE plugin_settings (
  id uuid UNIQUE NOT NULL DEFAULT gen_random_uuid(),
  plugin_id text NOT NULL REFERENCES plugins,
  scope text NOT NULL DEFAULT 'site' CHECK (char_length(scope) BETWEEN 1 AND 128),
  schema_version integer NOT NULL DEFAULT 1 CHECK (schema_version>0),
  revision integer NOT NULL CHECK (revision>0),
  values jsonb NOT NULL CHECK (jsonb_typeof(values)='object'),
  secret_refs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(secret_refs)='object'),
  updated_by uuid REFERENCES users,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY(plugin_id,scope,revision)
);
CREATE TRIGGER immutable_plugin_settings BEFORE UPDATE OR DELETE OR TRUNCATE ON plugin_settings
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

CREATE TABLE plugin_kv (
  plugin_id text NOT NULL REFERENCES plugins,
  key text NOT NULL CHECK (char_length(key) BETWEEN 1 AND 128),
  value bytea NOT NULL CHECK (octet_length(value)<=65536),
  revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY(plugin_id,key)
);

CREATE TABLE plugin_kv_backups (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  plugin_id text NOT NULL REFERENCES plugins,
  from_version text NOT NULL,
  to_version text NOT NULL,
  kv_snapshot jsonb NOT NULL CHECK (jsonb_typeof(kv_snapshot)='array'),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX plugin_kv_backups_recent ON plugin_kv_backups(plugin_id,created_at DESC);

CREATE TABLE plugin_events (
  event_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  type text NOT NULL CHECK (type IN (
    'user.created','user.disabled','ticket.opened','ticket.replied','ticket.closed','announcement.published',
    'order.created','order.cancelled','order.paid','payment.failed','refund.succeeded','balance.changed',
    'service.provisioned','service.renewed','service.suspended','service.resumed','service.terminated',
    'service.statusChanged','operation.uncertain'
  )),
  schema_version integer NOT NULL DEFAULT 1 CHECK (schema_version>0),
  aggregate_id uuid NOT NULL,
  sequence bigint NOT NULL CHECK (sequence>0),
  trace_id uuid NOT NULL DEFAULT gen_random_uuid(),
  data jsonb NOT NULL CHECK (jsonb_typeof(data)='object'),
  occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  UNIQUE(aggregate_id,type,sequence)
);

CREATE TABLE plugin_event_deliveries (
  event_id uuid NOT NULL REFERENCES plugin_events,
  plugin_id text NOT NULL REFERENCES plugins,
  handler text NOT NULL CHECK (char_length(handler) BETWEEN 1 AND 64),
  aggregate_id uuid NOT NULL,
  sequence bigint NOT NULL,
  state text NOT NULL DEFAULT 'queued'
    CHECK (state IN ('queued','running','done','isolated')),
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts>=0),
  next_run_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  lease_until timestamptz,
  lease_token bigint NOT NULL DEFAULT 0 CHECK (lease_token>=0),
  last_error text NOT NULL DEFAULT '',
  last_duration_ms integer NOT NULL DEFAULT 0 CHECK (last_duration_ms>=0),
  confirmed_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY(event_id,plugin_id),
  CHECK ((state='running')=(lease_until IS NOT NULL))
);
CREATE INDEX plugin_deliveries_due ON plugin_event_deliveries(next_run_at,aggregate_id,sequence)
  WHERE state='queued';
CREATE INDEX plugin_deliveries_expired ON plugin_event_deliveries(lease_until)
  WHERE state='running';
CREATE INDEX plugin_deliveries_order ON plugin_event_deliveries(plugin_id,aggregate_id,sequence)
  WHERE state IN ('queued','running','isolated');

CREATE TABLE plugin_invocations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  call_id uuid NOT NULL,
  plugin_id text NOT NULL REFERENCES plugins,
  version text NOT NULL,
  operation text NOT NULL CHECK (char_length(operation) BETWEEN 1 AND 64),
  outcome text NOT NULL CHECK (outcome IN ('success','denied','timeout','error','circuit_open')),
  error_code text NOT NULL DEFAULT '',
  safe_message text NOT NULL DEFAULT '',
  duration_ms integer NOT NULL DEFAULT 0 CHECK (duration_ms>=0),
  occurred_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX plugin_invocations_recent ON plugin_invocations(plugin_id,occurred_at DESC);
CREATE TRIGGER immutable_plugin_invocations BEFORE UPDATE OR DELETE OR TRUNCATE ON plugin_invocations
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();
