-- Stage 10: Generic REST upstream adapter, controlled local test endpoint
-- isolation, encrypted upstream credential tracking and audited manual closeout.

DO $$
DECLARE c record;
BEGIN
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='authorized_endpoints'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%base_url%'
 LOOP
   EXECUTE format('ALTER TABLE authorized_endpoints DROP CONSTRAINT %I', c.conname);
 END LOOP;

 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='upstream_accounts'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%plugin_id%'
 LOOP
   EXECUTE format('ALTER TABLE upstream_accounts DROP CONSTRAINT %I', c.conname);
 END LOOP;

 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='manual_interventions'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%link_resource%'
 LOOP
   EXECUTE format('ALTER TABLE manual_interventions DROP CONSTRAINT %I', c.conname);
 END LOOP;

 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='service_operation_events'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%manual_lookup%'
 LOOP
   EXECUTE format('ALTER TABLE service_operation_events DROP CONSTRAINT %I', c.conname);
 END LOOP;
END;
$$;

-- 1. Authorized endpoints: isolate controlled local/demo HTTP endpoints from production.
ALTER TABLE authorized_endpoints
  ADD COLUMN allow_local boolean NOT NULL DEFAULT false,
  ADD COLUMN updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  ADD CONSTRAINT authorized_endpoints_base_url_check CHECK (
    (NOT allow_local AND base_url ~ '^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?(/.*)?$')
    OR (allow_local AND base_url ~ '^https?://(127\.0\.0\.1|localhost|\[::1\])(:[0-9]{1,5})?(/.*)?$')
  );

CREATE FUNCTION guard_authorized_endpoint() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.allow_local AND NOT EXISTS (
   SELECT FROM installation WHERE singleton AND environment='demo'
 ) THEN
   RAISE EXCEPTION 'local test endpoints forbidden in production' USING ERRCODE='23514';
 END IF;
 IF NEW.base_url ~* '^http://' AND (NOT NEW.allow_local OR NOT EXISTS (
   SELECT FROM installation WHERE singleton AND environment='demo'
 )) THEN
   RAISE EXCEPTION 'non-https endpoint forbidden outside controlled demo local target' USING ERRCODE='23514';
 END IF;
 IF TG_OP='UPDATE' AND NEW.id IS DISTINCT FROM OLD.id THEN
   RAISE EXCEPTION 'immutable endpoint id' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_authorized_endpoints BEFORE INSERT OR UPDATE ON authorized_endpoints
  FOR EACH ROW EXECUTE FUNCTION guard_authorized_endpoint();
CREATE TRIGGER no_delete_authorized_endpoints BEFORE DELETE OR TRUNCATE ON authorized_endpoints
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

-- 2. Upstream accounts: enable built-in generic-rest adapter, FK to authorized_endpoints & secrets.
ALTER TABLE upstream_accounts
  ADD COLUMN secret_rotated_at timestamptz,
  ADD CONSTRAINT upstream_accounts_plugin_check CHECK (
    plugin_id IN ('placeholder','mock','generic-rest')
    OR plugin_id ~ '^[a-z][a-z0-9-]{0,31}(\.[a-z][a-z0-9-]{0,31}){1,6}$'
  ),
  ADD CONSTRAINT upstream_accounts_endpoint_fkey FOREIGN KEY(endpoint_id) REFERENCES authorized_endpoints(id),
  ADD CONSTRAINT upstream_accounts_secret_fkey FOREIGN KEY(secret_ref) REFERENCES secrets(id);

-- 3. Audited manual closeout actions (live-verified closeout & confirmed-unexecuted closeout).
ALTER TABLE manual_interventions
  ADD CONSTRAINT manual_interventions_action_check CHECK (
    action IN ('lookup','link_resource','retry','refund','close_verified','close_unexecuted')
  );

ALTER TABLE service_operation_events
  ADD CONSTRAINT service_operation_events_kind_check CHECK (
    kind IN (
      'created','dispatched','lookup','result','backoff','escalated',
      'manual_lookup','manual_link','manual_retry','manual_refund','manual_close','sync'
    )
  );
