-- Stage 09: Payment contract, external channels, callback deduplication,
-- suspense accounting and async/out-of-order safe refunds.

DO $$
DECLARE c record;
BEGIN
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='accounts'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%clearing%'
 LOOP
   EXECUTE format('ALTER TABLE accounts DROP CONSTRAINT %I', c.conname);
 END LOOP;

 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='ledger_transactions'::regclass AND contype='c'
     AND pg_get_constraintdef(oid) LIKE '%topup%'
 LOOP
   EXECUTE format('ALTER TABLE ledger_transactions DROP CONSTRAINT %I', c.conname);
 END LOOP;

 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='orders'::regclass AND contype='c'
     AND (pg_get_constraintdef(oid) LIKE '%pay_state%' OR pg_get_constraintdef(oid) LIKE '%settled_payment_id%')
 LOOP
   EXECUTE format('ALTER TABLE orders DROP CONSTRAINT %I', c.conname);
 END LOOP;

 -- Drop single-column UNIQUE(order_id) and UNIQUE(channel_id,provider_txn) on payments.
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='payments'::regclass AND contype='u'
     AND (pg_get_constraintdef(oid)='UNIQUE (order_id)' OR pg_get_constraintdef(oid)='UNIQUE (channel_id, provider_txn)')
 LOOP
   EXECUTE format('ALTER TABLE payments DROP CONSTRAINT %I', c.conname);
 END LOOP;

 -- Drop legacy CHECK constraints on payments (kind/channel and state='succeeded').
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='payments'::regclass AND contype='c'
     AND (pg_get_constraintdef(oid) LIKE '%channel_id%' OR pg_get_constraintdef(oid) LIKE '%succeeded%')
 LOOP
   EXECUTE format('ALTER TABLE payments DROP CONSTRAINT %I', c.conname);
 END LOOP;

 -- Drop strict 4-column FK from payments to orders so mismatch/suspense rows can record actual received amount/currency.
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='payments'::regclass AND contype='f'
     AND confrelid='orders'::regclass
 LOOP
   EXECUTE format('ALTER TABLE payments DROP CONSTRAINT %I', c.conname);
 END LOOP;

 -- Drop single-payment UNIQUE(payment_id) and legacy state/reason checks on refunds.
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='refunds'::regclass AND contype='u'
     AND pg_get_constraintdef(oid)='UNIQUE (payment_id)'
 LOOP
   EXECUTE format('ALTER TABLE refunds DROP CONSTRAINT %I', c.conname);
 END LOOP;
 FOR c IN
   SELECT conname FROM pg_constraint
   WHERE conrelid='refunds'::regclass AND contype='c'
     AND (pg_get_constraintdef(oid) LIKE '%succeeded%' OR pg_get_constraintdef(oid) LIKE '%customer_request%')
 LOOP
   EXECUTE format('ALTER TABLE refunds DROP CONSTRAINT %I', c.conname);
 END LOOP;
END;
$$;

-- 1. Suspense ledger account & expanded ledger transaction kinds.
ALTER TABLE accounts
  ADD CONSTRAINT accounts_owner_type_check CHECK (owner_type IN ('user','clearing','sales','suspense'));
INSERT INTO accounts(owner_type,owner_id,currency)
  SELECT 'suspense',site_id,currency FROM installation CROSS JOIN ledger_control
  ON CONFLICT DO NOTHING;

ALTER TABLE ledger_transactions
  ADD CONSTRAINT ledger_transactions_kind_check CHECK (
    kind IN ('topup','purchase','renew','external_purchase','external_renew','suspense','reversal')
  );

-- 2. Orders: support refund_pending and external channel top-up orders.
ALTER TABLE orders
  ADD CONSTRAINT orders_pay_state_check CHECK (
    pay_state IN ('unpaid','cancelled','expired','paid','refund_pending','refunded')
  ),
  ADD CONSTRAINT orders_settled_payment_check CHECK (
    (pay_state IN ('paid','refund_pending','refunded'))=(settled_payment_id IS NOT NULL)
  );

CREATE OR REPLACE FUNCTION check_order_item() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NOT EXISTS (
   SELECT FROM orders o
   LEFT JOIN quotes q ON q.id=o.quote_id
   LEFT JOIN services s ON s.id=NEW.target_service_id
   WHERE o.id=NEW.order_id AND (
     (o.kind='topup' AND NEW.product_id IS NULL AND NEW.mapping_id IS NULL AND NEW.target_service_id IS NULL
       AND NEW.snapshot->>'name' IN ('演示充值','余额充值')
       AND NEW.snapshot->>'amountMinor'=o.amount_minor::text
       AND NEW.snapshot->>'currency'=o.currency)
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

-- 3. Payment channels with Vault secret reference and strict production guard against demo channels.
ALTER TABLE payment_channels
  ADD COLUMN name text NOT NULL DEFAULT '' CHECK (char_length(name)<=64),
  ADD COLUMN secret_ref uuid REFERENCES secrets(id),
  ADD COLUMN secret_rotated_at timestamptz,
  ADD COLUMN config jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(config)='object'),
  ADD COLUMN version bigint NOT NULL DEFAULT 1 CHECK (version>0),
  ADD COLUMN created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  ADD COLUMN updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  ADD CONSTRAINT payment_channels_plugin_format CHECK (plugin_id ~ '^[a-z0-9][a-z0-9._-]{1,63}$'),
  ADD CONSTRAINT payment_channels_account_ref_check CHECK (char_length(account_ref) BETWEEN 1 AND 128);

CREATE FUNCTION guard_payment_channel() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF (NEW.plugin_id='demo-checkout' OR NEW.plugin_id LIKE 'demo%') AND NOT EXISTS (
   SELECT FROM installation WHERE singleton AND environment='demo'
 ) THEN
   RAISE EXCEPTION 'demo payment channel forbidden in production' USING ERRCODE='23514';
 END IF;
 IF TG_OP='UPDATE' THEN
   IF NEW.id IS DISTINCT FROM OLD.id
     OR NEW.plugin_id IS DISTINCT FROM OLD.plugin_id
     OR NEW.account_ref IS DISTINCT FROM OLD.account_ref
     OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
     RAISE EXCEPTION 'immutable payment channel identity' USING ERRCODE='23514';
   END IF;
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_payment_channel BEFORE INSERT OR UPDATE ON payment_channels
  FOR EACH ROW EXECUTE FUNCTION guard_payment_channel();
CREATE TRIGGER no_delete_payment_channels BEFORE DELETE OR TRUNCATE ON payment_channels
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

-- 4. Payments: support pending checkout attempts, external provider_txn uniqueness,
--    suspense/mismatch records, and strict immutability once posted to the ledger.
DROP TRIGGER immutable_payment ON payments;

ALTER TABLE payments
  ALTER COLUMN provider_txn TYPE text USING provider_txn::text,
  ALTER COLUMN provider_txn DROP NOT NULL,
  ALTER COLUMN provider_txn DROP DEFAULT,
  ALTER COLUMN verified_at DROP NOT NULL,
  ALTER COLUMN verified_at DROP DEFAULT,
  ALTER COLUMN txn_id DROP NOT NULL,
  ALTER COLUMN state SET DEFAULT 'pending',
  ADD COLUMN payment_channel_id uuid REFERENCES payment_channels(id),
  ADD COLUMN attempt_ref text UNIQUE NOT NULL DEFAULT ('PA'||upper(replace(gen_random_uuid()::text,'-',''))),
  ADD COLUMN account_ref text NOT NULL DEFAULT '' CHECK (char_length(account_ref)<=128),
  ADD COLUMN checkout_url text NOT NULL DEFAULT '' CHECK (char_length(checkout_url)<=512),
  ADD COLUMN remote_ref text NOT NULL DEFAULT '' CHECK (char_length(remote_ref)<=128),
  ADD COLUMN expires_at timestamptz,
  ADD COLUMN expected_amount_minor bigint CHECK (expected_amount_minor IS NULL OR expected_amount_minor>=0),
  ADD COLUMN expected_currency text NOT NULL DEFAULT '' CHECK (expected_currency='' OR expected_currency ~ '^[A-Z]{3}$'),
  ADD COLUMN anomaly_reason text NOT NULL DEFAULT ''
    CHECK (anomaly_reason IN ('','amount_mismatch','currency_mismatch','late_cancelled','late_expired','duplicate_payment')),
  ADD COLUMN anomaly_detail jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(anomaly_detail)='object'),
  ADD COLUMN last_error text NOT NULL DEFAULT '' CHECK (char_length(last_error)<=256),
  ADD COLUMN created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  ADD COLUMN updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  ADD CONSTRAINT payments_order_id_fkey FOREIGN KEY(order_id) REFERENCES orders(id),
  ADD CONSTRAINT payments_state_check CHECK (state IN ('pending','succeeded','failed','expired','suspense','mismatch')),
  ADD CONSTRAINT payments_channel_binding_check CHECK (
    (channel_id IN ('balance','demo') AND payment_channel_id IS NULL)
    OR (payment_channel_id IS NOT NULL AND channel_id=payment_channel_id::text)
  ),
  ADD CONSTRAINT payments_no_balance_topup_check CHECK (NOT (kind='topup' AND channel_id='balance')),
  ADD CONSTRAINT payments_demo_topup_only_check CHECK (channel_id<>'demo' OR kind='topup'),
  ADD CONSTRAINT payments_settled_requires_txn CHECK (
    state<>'succeeded' OR (txn_id IS NOT NULL AND verified_at IS NOT NULL AND provider_txn IS NOT NULL)
  ),
  ADD CONSTRAINT payments_suspense_requires_txn CHECK (
    state<>'suspense' OR (txn_id IS NOT NULL AND verified_at IS NOT NULL AND provider_txn IS NOT NULL)
  ),
  ADD CONSTRAINT payments_provider_txn_len CHECK (provider_txn IS NULL OR char_length(provider_txn) BETWEEN 1 AND 128);

CREATE UNIQUE INDEX payments_channel_provider_txn ON payments(channel_id,provider_txn)
  WHERE provider_txn IS NOT NULL;
CREATE INDEX payments_by_order ON payments(order_id,created_at DESC);
CREATE INDEX payments_anomalies ON payments(state,created_at DESC)
  WHERE state IN ('suspense','mismatch');
CREATE INDEX payments_pending ON payments(created_at DESC) WHERE state='pending';

CREATE FUNCTION guard_payment_change() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.state='succeeded' THEN
   IF NOT EXISTS (
     SELECT FROM orders o
     WHERE o.id=NEW.order_id AND o.kind=NEW.kind AND o.currency=NEW.currency AND o.amount_minor=NEW.amount_minor
   ) THEN
     RAISE EXCEPTION 'settled payment must match order amount, currency and kind' USING ERRCODE='23514';
   END IF;
 END IF;
 IF TG_OP='UPDATE' THEN
   IF NEW.id IS DISTINCT FROM OLD.id
     OR NEW.order_id IS DISTINCT FROM OLD.order_id
     OR NEW.kind IS DISTINCT FROM OLD.kind
     OR NEW.channel_id IS DISTINCT FROM OLD.channel_id
     OR NEW.payment_channel_id IS DISTINCT FROM OLD.payment_channel_id
     OR NEW.attempt_no IS DISTINCT FROM OLD.attempt_no
     OR NEW.attempt_ref IS DISTINCT FROM OLD.attempt_ref
     OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
     RAISE EXCEPTION 'immutable payment identity' USING ERRCODE='23514';
   END IF;
   IF OLD.provider_txn IS NOT NULL AND NEW.provider_txn IS DISTINCT FROM OLD.provider_txn THEN
     RAISE EXCEPTION 'provider_txn is immutable once assigned' USING ERRCODE='23514';
   END IF;
   IF OLD.txn_id IS NOT NULL THEN
     IF NEW.txn_id IS DISTINCT FROM OLD.txn_id
       OR NEW.amount_minor IS DISTINCT FROM OLD.amount_minor
       OR NEW.currency IS DISTINCT FROM OLD.currency
       OR NEW.state IS DISTINCT FROM OLD.state
       OR NEW.verified_at IS DISTINCT FROM OLD.verified_at
       OR NEW.anomaly_reason IS DISTINCT FROM OLD.anomaly_reason THEN
       RAISE EXCEPTION 'posted payment record is immutable' USING ERRCODE='23514';
     END IF;
   END IF;
   IF OLD.state IN ('succeeded','suspense','mismatch') AND NEW.state IN ('pending','failed','expired') THEN
     RAISE EXCEPTION 'final payment cannot revert to non-final state' USING ERRCODE='23514';
   END IF;
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_payment BEFORE INSERT OR UPDATE ON payments
  FOR EACH ROW EXECUTE FUNCTION guard_payment_change();
CREATE TRIGGER no_delete_payments BEFORE DELETE OR TRUNCATE ON payments
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

-- 5. Refunds: support async pending/succeeded/failed/manual states, balance hold
--    tracking for top-up refunds, unique request_key, and terminal monotonicity.
DROP TRIGGER immutable_refund ON refunds;

ALTER TABLE refunds
  ALTER COLUMN txn_id DROP NOT NULL,
  ALTER COLUMN state SET DEFAULT 'pending',
  ADD COLUMN remote_ref text NOT NULL DEFAULT '' CHECK (char_length(remote_ref)<=128),
  ADD COLUMN held_minor bigint NOT NULL DEFAULT 0 CHECK (held_minor>=0),
  ADD COLUMN last_error text NOT NULL DEFAULT '' CHECK (char_length(last_error)<=256),
  ADD COLUMN note text NOT NULL DEFAULT '' CHECK (char_length(note)<=256),
  ADD COLUMN completed_at timestamptz,
  ADD COLUMN updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  ADD CONSTRAINT refunds_request_key_unique UNIQUE(request_key),
  ADD CONSTRAINT refunds_state_check CHECK (state IN ('pending','succeeded','failed','manual')),
  ADD CONSTRAINT refunds_reason_check CHECK (
    reason IN ('duplicate','undelivered','reconciliation','customer_request','late_payment','amount_mismatch')
  );

CREATE UNIQUE INDEX refunds_active_per_payment ON refunds(payment_id)
  WHERE state IN ('pending','succeeded','manual');
CREATE INDEX refunds_by_payment ON refunds(payment_id,created_at DESC);
CREATE INDEX refunds_by_state ON refunds(state,created_at DESC);

CREATE FUNCTION guard_refund_change() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NEW.id IS DISTINCT FROM OLD.id
   OR NEW.refund_no IS DISTINCT FROM OLD.refund_no
   OR NEW.payment_id IS DISTINCT FROM OLD.payment_id
   OR NEW.request_key IS DISTINCT FROM OLD.request_key
   OR NEW.actor IS DISTINCT FROM OLD.actor
   OR NEW.reason IS DISTINCT FROM OLD.reason
   OR NEW.amount_minor IS DISTINCT FROM OLD.amount_minor
   OR NEW.currency IS DISTINCT FROM OLD.currency
   OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
   RAISE EXCEPTION 'immutable refund identity' USING ERRCODE='23514';
 END IF;
 IF OLD.state IN ('succeeded','failed') THEN
   IF NEW.state IS DISTINCT FROM OLD.state OR NEW.txn_id IS DISTINCT FROM OLD.txn_id THEN
     RAISE EXCEPTION 'terminal refund cannot transition' USING ERRCODE='23514';
   END IF;
 END IF;
 IF OLD.txn_id IS NOT NULL AND NEW.txn_id IS DISTINCT FROM OLD.txn_id THEN
   RAISE EXCEPTION 'refund ledger posting is immutable' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_refund BEFORE UPDATE ON refunds
  FOR EACH ROW EXECUTE FUNCTION guard_refund_change();
CREATE TRIGGER no_delete_refunds BEFORE DELETE OR TRUNCATE ON refunds
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

-- 6. Channel callback event deduplication & immutable audit log.
CREATE TABLE payment_events (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  channel_id uuid NOT NULL REFERENCES payment_channels(id),
  event_key text NOT NULL CHECK (char_length(event_key) BETWEEN 1 AND 128),
  event_kind text NOT NULL DEFAULT 'payment' CHECK (event_kind IN ('payment','refund')),
  payload_digest bytea NOT NULL CHECK (octet_length(payload_digest)=32),
  provider_txn text CHECK (provider_txn IS NULL OR char_length(provider_txn)<=128),
  attempt_ref text NOT NULL DEFAULT '' CHECK (char_length(attempt_ref)<=128),
  order_id uuid REFERENCES orders(id),
  payment_id uuid REFERENCES payments(id),
  refund_id uuid REFERENCES refunds(id),
  notice_status text NOT NULL DEFAULT '' CHECK (char_length(notice_status)<=64),
  amount_minor bigint,
  currency text NOT NULL DEFAULT '' CHECK (currency='' OR currency ~ '^[A-Z]{3}$'),
  result text NOT NULL CHECK (result IN (
    'settled','suspense','mismatch','failed','ignored_duplicate',
    'refund_succeeded','refund_pending','refund_failed','refund_ignored_stale',
    'rejected_conflict','rejected_account','rejected_not_found'
  )),
  detail jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(detail)='object'),
  received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  UNIQUE(channel_id,event_key)
);
CREATE INDEX payment_events_by_channel ON payment_events(channel_id,received_at DESC);
CREATE INDEX payment_events_by_order ON payment_events(order_id,received_at DESC) WHERE order_id IS NOT NULL;
CREATE INDEX payment_events_by_payment ON payment_events(payment_id,received_at DESC) WHERE payment_id IS NOT NULL;
CREATE TRIGGER immutable_payment_events BEFORE UPDATE OR DELETE OR TRUNCATE ON payment_events
  FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

-- 7. Demo-only checkout & refund provider persistence (forbidden in production).
CREATE TABLE demo_payment_sessions (
  attempt_ref text PRIMARY KEY CHECK (char_length(attempt_ref) BETWEEN 1 AND 128),
  channel_id uuid NOT NULL REFERENCES payment_channels(id),
  order_id uuid NOT NULL REFERENCES orders(id),
  provider_txn text NOT NULL UNIQUE CHECK (char_length(provider_txn) BETWEEN 1 AND 128),
  amount_minor bigint NOT NULL CHECK (amount_minor>=0),
  currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','paid','failed','expired')),
  expires_at timestamptz NOT NULL,
  paid_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE demo_payment_refunds (
  refund_no text PRIMARY KEY CHECK (char_length(refund_no) BETWEEN 1 AND 128),
  channel_id uuid NOT NULL REFERENCES payment_channels(id),
  provider_txn text NOT NULL CHECK (char_length(provider_txn) BETWEEN 1 AND 128),
  remote_ref text NOT NULL UNIQUE CHECK (char_length(remote_ref) BETWEEN 1 AND 128),
  amount_minor bigint NOT NULL CHECK (amount_minor>=0),
  currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','succeeded','failed')),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE FUNCTION guard_demo_payment_store() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NOT EXISTS (SELECT FROM installation WHERE singleton AND environment='demo') THEN
   RAISE EXCEPTION 'demo payment store forbidden in production' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER protect_demo_sessions BEFORE INSERT OR UPDATE ON demo_payment_sessions
  FOR EACH ROW EXECUTE FUNCTION guard_demo_payment_store();
CREATE TRIGGER protect_demo_refunds BEFORE INSERT OR UPDATE ON demo_payment_refunds
  FOR EACH ROW EXECUTE FUNCTION guard_demo_payment_store();
