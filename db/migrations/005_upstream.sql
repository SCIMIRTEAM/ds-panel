ALTER TABLE upstream_accounts
  ADD COLUMN config jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(config)='object'),
  ADD COLUMN sync_minutes integer NOT NULL DEFAULT 15 CHECK (sync_minutes BETWEEN 5 AND 1440),
  ADD COLUMN updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  ADD CONSTRAINT upstream_accounts_plugin_check CHECK (plugin_id IN ('placeholder','mock'));

CREATE TABLE services (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  service_no text UNIQUE NOT NULL DEFAULT ('SV'||upper(replace(gen_random_uuid()::text,'-',''))),
  user_id uuid NOT NULL REFERENCES users,
  origin_item_id uuid NOT NULL UNIQUE REFERENCES order_items(order_id),
  product_id uuid NOT NULL REFERENCES products,
  mapping_id uuid NOT NULL,
  account_id uuid NOT NULL REFERENCES upstream_accounts,
  remote_id text CHECK (remote_id IS NULL OR char_length(remote_id) BETWEEN 1 AND 128),
  name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 96),
  cycle text NOT NULL CHECK (cycle IN ('month','quarter','year')),
  options jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(options)='object'),
  status text NOT NULL DEFAULT 'provisioning'
    CHECK (status IN ('provisioning','active','suspended','terminating','terminated','unknown')),
  last_trusted_status text NOT NULL DEFAULT 'provisioning'
    CHECK (last_trusted_status IN ('provisioning','active','suspended','terminating','terminated')),
  raw_remote_status text NOT NULL DEFAULT '',
  suspend_reason text NOT NULL DEFAULT ''
    CHECK (suspend_reason IN ('','overdue','risk_control','admin_hold','user_request')),
  expires_at timestamptz,
  remote_revision bigint NOT NULL DEFAULT 0 CHECK (remote_revision>=0),
  observed_at timestamptz,
  last_change_at timestamptz,
  last_sync_at timestamptz,
  next_sync_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  termination_intent_id uuid,
  termination_reason text NOT NULL DEFAULT '' CHECK (char_length(termination_reason)<=128),
  termination_requested_at timestamptz,
  termination_requested_by uuid REFERENCES users,
  version bigint NOT NULL DEFAULT 1 CHECK (version>0),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  FOREIGN KEY(product_id,mapping_id) REFERENCES product_mappings(product_id,id)
);
CREATE UNIQUE INDEX services_account_remote ON services(account_id,remote_id) WHERE remote_id IS NOT NULL;
CREATE INDEX services_by_user ON services(user_id,created_at DESC);
CREATE INDEX services_by_status_expiry ON services(status,expires_at);
CREATE INDEX services_due_sync ON services(next_sync_at,id)
  WHERE status IN ('active','suspended','unknown') AND remote_id IS NOT NULL;

CREATE FUNCTION check_upstream_account() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.plugin_id='mock' AND NOT EXISTS (
   SELECT FROM installation WHERE singleton AND environment='demo'
 ) THEN
   RAISE EXCEPTION 'mock adapter forbidden in production' USING ERRCODE='23514';
 END IF;
 IF TG_OP='UPDATE' AND NEW.plugin_id IS DISTINCT FROM OLD.plugin_id
   AND EXISTS (SELECT FROM services WHERE account_id=OLD.id) THEN
   RAISE EXCEPTION 'cannot change adapter plugin with existing services' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER guard_upstream_account BEFORE INSERT OR UPDATE ON upstream_accounts
  FOR EACH ROW EXECUTE FUNCTION check_upstream_account();

CREATE FUNCTION guard_service_transition() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.id IS DISTINCT FROM OLD.id
   OR NEW.service_no IS DISTINCT FROM OLD.service_no
   OR NEW.user_id IS DISTINCT FROM OLD.user_id
   OR NEW.origin_item_id IS DISTINCT FROM OLD.origin_item_id
   OR NEW.product_id IS DISTINCT FROM OLD.product_id
   OR NEW.mapping_id IS DISTINCT FROM OLD.mapping_id
   OR NEW.account_id IS DISTINCT FROM OLD.account_id
   OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
   RAISE EXCEPTION 'immutable service identity' USING ERRCODE='23514';
 END IF;
 IF OLD.remote_id IS NOT NULL AND NEW.remote_id IS DISTINCT FROM OLD.remote_id THEN
   RAISE EXCEPTION 'remote_id is immutable once assigned' USING ERRCODE='23514';
 END IF;
 IF OLD.status='terminated' AND NEW.status<>'terminated' THEN
   RAISE EXCEPTION 'terminated service cannot be revived' USING ERRCODE='23514';
 END IF;
 IF NEW.remote_revision<OLD.remote_revision THEN
   RAISE EXCEPTION 'remote revision cannot decrease' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_service BEFORE UPDATE ON services
  FOR EACH ROW EXECUTE FUNCTION guard_service_transition();
CREATE TRIGGER no_delete_services BEFORE DELETE OR TRUNCATE ON services
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

DO $$
DECLARE c record;
BEGIN
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='orders'::regclass AND contype='c'
     AND (pg_get_constraintdef(oid) LIKE '%delivery_state%' OR pg_get_constraintdef(oid) LIKE '%quote_id%')
 LOOP
   EXECUTE format('ALTER TABLE orders DROP CONSTRAINT %I', c.conname);
 END LOOP;
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='payments'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%channel_id%'
 LOOP
   EXECUTE format('ALTER TABLE payments DROP CONSTRAINT %I', c.conname);
 END LOOP;
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='ledger_transactions'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%topup%'
 LOOP
   EXECUTE format('ALTER TABLE ledger_transactions DROP CONSTRAINT %I', c.conname);
 END LOOP;
END;
$$;

ALTER TABLE orders
  ADD CONSTRAINT orders_kind_quote_check CHECK (
    (kind='purchase' AND quote_id IS NOT NULL)
    OR (kind='renew' AND quote_id IS NULL AND amount_minor>=0)
    OR (kind='topup' AND quote_id IS NULL AND amount_minor>0 AND delivery_state='not_required')
  ),
  ADD CONSTRAINT orders_delivery_state_check CHECK (
    delivery_state IN ('not_required','waiting','processing','succeeded','failed','uncertain')
  );

ALTER TABLE order_items
  ADD CONSTRAINT order_items_target_service_fkey FOREIGN KEY(target_service_id) REFERENCES services(id);

ALTER TABLE payments
  ADD CONSTRAINT payments_kind_channel_check CHECK (
    (kind='topup' AND channel_id='demo')
    OR (kind IN ('purchase','renew') AND channel_id='balance')
  );

ALTER TABLE ledger_transactions
  ADD CONSTRAINT ledger_transactions_kind_check CHECK (
    kind IN ('topup','purchase','renew','reversal')
  );

CREATE OR REPLACE FUNCTION check_order_item() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NOT EXISTS (
   SELECT FROM orders o
   LEFT JOIN quotes q ON q.id=o.quote_id
   LEFT JOIN services s ON s.id=NEW.target_service_id
   WHERE o.id=NEW.order_id AND (
     (o.kind='topup' AND NEW.product_id IS NULL AND NEW.mapping_id IS NULL AND NEW.target_service_id IS NULL
       AND NEW.snapshot=jsonb_build_object('name','演示充值','amountMinor',o.amount_minor::text,'currency',o.currency))
     OR (o.kind='purchase' AND NEW.target_service_id IS NULL
       AND q.product_id=NEW.product_id AND q.mapping_id=NEW.mapping_id AND q.snapshot=NEW.snapshot)
     OR (o.kind='renew' AND NEW.target_service_id IS NOT NULL AND s.id=NEW.target_service_id
       AND s.user_id=o.user_id AND s.product_id=NEW.product_id AND s.mapping_id=NEW.mapping_id
       AND NEW.snapshot->>'amountMinor'=o.amount_minor::text
       AND NEW.snapshot->>'currency'=o.currency
       AND NEW.snapshot->>'serviceId'=s.id::text)
   )
 ) THEN RAISE EXCEPTION 'item does not match order'; END IF;
 RETURN NEW;
END;
$$;

CREATE TABLE service_operations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  service_id uuid NOT NULL REFERENCES services,
  account_id uuid NOT NULL REFERENCES upstream_accounts,
  order_item_id uuid REFERENCES order_items(order_id),
  action text NOT NULL CHECK (action IN ('provision','renew','suspend','resume','terminate')),
  request_key text NOT NULL UNIQUE CHECK (char_length(request_key) BETWEEN 1 AND 128),
  adapter_version text NOT NULL DEFAULT 'mock/v1',
  remote_task_id text NOT NULL DEFAULT '',
  state text NOT NULL DEFAULT 'queued'
    CHECK (state IN ('queued','running','pending','checking','uncertain','succeeded','rejected','manual','refunded')),
  expected_version bigint NOT NULL CHECK (expected_version>0),
  request_payload jsonb NOT NULL CHECK (jsonb_typeof(request_payload)='object'),
  reason_code text NOT NULL DEFAULT '',
  intent_id uuid,
  actor uuid REFERENCES users,
  result_outcome text NOT NULL DEFAULT ''
    CHECK (result_outcome IN ('','succeeded','pending','rejected','unknown')),
  error_code text NOT NULL DEFAULT '',
  safe_message text NOT NULL DEFAULT '',
  result_digest text NOT NULL DEFAULT '',
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts>=0),
  lookup_attempts integer NOT NULL DEFAULT 0 CHECK (lookup_attempts>=0),
  first_sent_at timestamptz,
  next_check_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  lease_until timestamptz,
  lease_token bigint NOT NULL DEFAULT 0 CHECK (lease_token>=0),
  completed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  CHECK ((state='running')=(lease_until IS NOT NULL)),
  CHECK (action<>'terminate' OR intent_id IS NOT NULL)
);
CREATE UNIQUE INDEX service_ops_order_action ON service_operations(order_item_id,action)
  WHERE order_item_id IS NOT NULL;
CREATE UNIQUE INDEX service_ops_active_per_service ON service_operations(service_id)
  WHERE state IN ('queued','running','pending','checking','uncertain','manual');
CREATE INDEX service_ops_due ON service_operations(next_check_at,id)
  WHERE state IN ('queued','pending','checking');
CREATE INDEX service_ops_expired_leases ON service_operations(lease_until) WHERE state='running';
CREATE INDEX service_ops_by_service ON service_operations(service_id,created_at DESC);

CREATE FUNCTION guard_operation_immutability() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.id IS DISTINCT FROM OLD.id
   OR NEW.service_id IS DISTINCT FROM OLD.service_id
   OR NEW.account_id IS DISTINCT FROM OLD.account_id
   OR NEW.order_item_id IS DISTINCT FROM OLD.order_item_id
   OR NEW.action IS DISTINCT FROM OLD.action
   OR NEW.request_key IS DISTINCT FROM OLD.request_key
   OR NEW.expected_version IS DISTINCT FROM OLD.expected_version
   OR NEW.request_payload IS DISTINCT FROM OLD.request_payload
   OR NEW.intent_id IS DISTINCT FROM OLD.intent_id
   OR NEW.actor IS DISTINCT FROM OLD.actor
   OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
   RAISE EXCEPTION 'immutable operation request fields' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_operation BEFORE UPDATE ON service_operations
  FOR EACH ROW EXECUTE FUNCTION guard_operation_immutability();
CREATE TRIGGER no_delete_operations BEFORE DELETE OR TRUNCATE ON service_operations
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

CREATE TABLE service_operation_events (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  operation_id uuid NOT NULL REFERENCES service_operations,
  service_id uuid NOT NULL REFERENCES services,
  kind text NOT NULL CHECK (kind IN (
    'created','dispatched','lookup','result','backoff','escalated',
    'manual_lookup','manual_link','manual_retry','manual_refund','sync'
  )),
  outcome text NOT NULL DEFAULT '',
  error_code text NOT NULL DEFAULT '',
  message text NOT NULL DEFAULT '',
  actor uuid REFERENCES users,
  evidence jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(evidence)='object'),
  occurred_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX op_events_by_op ON service_operation_events(operation_id,occurred_at ASC,id);
CREATE INDEX op_events_by_service ON service_operation_events(service_id,occurred_at DESC,id);
CREATE TRIGGER immutable_op_events BEFORE UPDATE OR DELETE OR TRUNCATE ON service_operation_events
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

CREATE TABLE manual_interventions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  operation_id uuid NOT NULL REFERENCES service_operations,
  service_id uuid NOT NULL REFERENCES services,
  actor uuid NOT NULL REFERENCES users,
  action text NOT NULL CHECK (action IN ('lookup','link_resource','retry','refund')),
  reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 256),
  evidence text NOT NULL CHECK (char_length(evidence) BETWEEN 1 AND 1000),
  remote_id text,
  request_id uuid NOT NULL UNIQUE,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX interventions_by_op ON manual_interventions(operation_id,created_at DESC);
CREATE TRIGGER immutable_interventions BEFORE UPDATE OR DELETE OR TRUNCATE ON manual_interventions
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

CREATE TABLE service_sync_queue (
  service_id uuid PRIMARY KEY REFERENCES services,
  account_id uuid NOT NULL REFERENCES upstream_accounts,
  run_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  requested_manual boolean NOT NULL DEFAULT false,
  lease_until timestamptz,
  lease_token bigint NOT NULL DEFAULT 0 CHECK (lease_token>=0),
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts>=0),
  last_error text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX sync_queue_due ON service_sync_queue(run_at,service_id) WHERE lease_until IS NULL;
CREATE INDEX sync_queue_expired ON service_sync_queue(lease_until) WHERE lease_until IS NOT NULL;
CREATE INDEX sync_queue_by_account ON service_sync_queue(account_id,run_at);

-- Durable private storage used exclusively by the demo/test Mock adapter.
CREATE TABLE mock_accounts (
  account_id uuid PRIMARY KEY REFERENCES upstream_accounts,
  mode text NOT NULL DEFAULT 'immediate'
    CHECK (mode IN ('immediate','delayed','quota_exceeded','disconnect','out_of_order')),
  clock_offset_seconds bigint NOT NULL DEFAULT 0,
  delay_seconds integer NOT NULL DEFAULT 5 CHECK (delay_seconds BETWEEN 0 AND 3600),
  supports_resume boolean NOT NULL DEFAULT true,
  supports_lookup boolean NOT NULL DEFAULT true,
  unknown_status boolean NOT NULL DEFAULT false,
  stale_sync_pending boolean NOT NULL DEFAULT false,
  stale_snapshot jsonb,
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE mock_instances (
  account_id uuid NOT NULL REFERENCES mock_accounts,
  remote_id text NOT NULL CHECK (char_length(remote_id) BETWEEN 1 AND 128),
  service_ref uuid NOT NULL,
  remote_sku text NOT NULL,
  options jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(options)='object'),
  status text NOT NULL CHECK (status IN ('provisioning','active','suspended','terminating','terminated','unknown')),
  raw_status text NOT NULL DEFAULT 'running',
  suspend_reason text NOT NULL DEFAULT '',
  expires_at timestamptz NOT NULL,
  revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY(account_id,remote_id),
  UNIQUE(account_id,service_ref)
);
CREATE TABLE mock_operations (
  account_id uuid NOT NULL REFERENCES mock_accounts,
  request_key text NOT NULL CHECK (char_length(request_key) BETWEEN 1 AND 128),
  operation_id uuid NOT NULL,
  remote_task_id text NOT NULL,
  action text NOT NULL CHECK (action IN ('provision','renew','suspend','resume','terminate')),
  remote_id text NOT NULL DEFAULT '',
  service_ref uuid NOT NULL,
  outcome text NOT NULL CHECK (outcome IN ('succeeded','pending','rejected','unknown')),
  error_code text NOT NULL DEFAULT '',
  safe_message text NOT NULL DEFAULT '',
  effective_at timestamptz,
  expires_at timestamptz,
  revision bigint NOT NULL DEFAULT 0 CHECK (revision>=0),
  complete_at timestamptz,
  payload jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload)='object'),
  created_at timestamptz NOT NULL,
  PRIMARY KEY(account_id,request_key)
);
CREATE INDEX mock_ops_by_task ON mock_operations(account_id,remote_task_id);

CREATE FUNCTION check_mock_demo() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NOT EXISTS (SELECT FROM installation WHERE singleton AND environment='demo') THEN
   RAISE EXCEPTION 'mock storage forbidden in production' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER guard_mock_accounts BEFORE INSERT OR UPDATE ON mock_accounts
  FOR EACH ROW EXECUTE FUNCTION check_mock_demo();
CREATE TRIGGER guard_mock_instances BEFORE INSERT OR UPDATE ON mock_instances
  FOR EACH ROW EXECUTE FUNCTION check_mock_demo();
CREATE TRIGGER guard_mock_operations BEFORE INSERT OR UPDATE ON mock_operations
  FOR EACH ROW EXECUTE FUNCTION check_mock_demo();

INSERT INTO permissions(code,name) VALUES
  ('service.use','管理本人实例'),
  ('service.terminate','执行实例终止')
  ON CONFLICT DO NOTHING;

INSERT INTO role_permissions(role_id,permission_id)
  SELECT r.id,p.id FROM roles r CROSS JOIN permissions p
  WHERE p.code='service.use'
    OR (r.code IN ('owner','operations') AND p.code='service.terminate')
    OR (r.code IN ('owner','admin','operations') AND p.code='delivery.read')
  ON CONFLICT DO NOTHING;
