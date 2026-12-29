CREATE TABLE ledger_control (
  currency text PRIMARY KEY,
  frozen boolean NOT NULL DEFAULT false
);
INSERT INTO ledger_control(currency) SELECT value FROM site_settings WHERE key='currency';

CREATE TABLE accounts (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  owner_type text NOT NULL CHECK (owner_type IN ('user','clearing','sales')),
  owner_id uuid NOT NULL,
  currency text NOT NULL REFERENCES ledger_control,
  balance_minor bigint NOT NULL DEFAULT 0,
  held_minor bigint NOT NULL DEFAULT 0 CHECK (held_minor>=0),
  CHECK (owner_type<>'user' OR balance_minor>=held_minor),
  UNIQUE(owner_type,owner_id,currency),
  UNIQUE(id,currency)
);
CREATE UNIQUE INDEX system_accounts ON accounts(owner_type,currency) WHERE owner_type<>'user';
INSERT INTO accounts(owner_type,owner_id,currency)
 SELECT 'user',u.id,c.currency FROM users u CROSS JOIN ledger_control c;
INSERT INTO accounts(owner_type,owner_id,currency)
 SELECT k,site_id,currency FROM installation CROSS JOIN ledger_control CROSS JOIN unnest(ARRAY['sales','clearing']) k;

CREATE FUNCTION allocate_wallet() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path FROM CURRENT AS $$
BEGIN
 INSERT INTO accounts(owner_type,owner_id,currency) SELECT 'user',NEW.id,currency FROM ledger_control;
 RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION allocate_wallet() FROM PUBLIC;
CREATE TRIGGER new_wallet AFTER INSERT ON users FOR EACH ROW EXECUTE FUNCTION allocate_wallet();

CREATE TABLE ledger_transactions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  business_key text NOT NULL UNIQUE,
  kind text NOT NULL CHECK (kind IN ('topup','purchase','reversal')),
  currency text NOT NULL REFERENCES ledger_control,
  reversal_of uuid UNIQUE REFERENCES ledger_transactions,
  request_id uuid NOT NULL DEFAULT gen_random_uuid(),
  posted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  posting_xid xid8 NOT NULL DEFAULT pg_current_xact_id(),
  CHECK ((kind='reversal')=(reversal_of IS NOT NULL) AND reversal_of IS DISTINCT FROM id),
  UNIQUE(id,currency)
);
CREATE TABLE ledger_entries (
  txn_id uuid NOT NULL,
  account_id uuid NOT NULL,
  currency text NOT NULL,
  delta_minor bigint NOT NULL,
  PRIMARY KEY(txn_id,account_id),
  FOREIGN KEY(txn_id,currency) REFERENCES ledger_transactions(id,currency),
  FOREIGN KEY(account_id,currency) REFERENCES accounts(id,currency)
);
CREATE INDEX account_entries ON ledger_entries(account_id,txn_id);
CREATE INDEX recent_postings ON ledger_transactions(posted_at DESC);
CREATE TRIGGER immutable_transactions BEFORE UPDATE OR DELETE OR TRUNCATE ON ledger_transactions
 FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();
CREATE TRIGGER immutable_entries BEFORE UPDATE OR DELETE OR TRUNCATE ON ledger_entries
 FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

-- No additional line can be attached to an already committed posting.
-- Apply the snapshot only for rows actually inserted, never on a conflict.
CREATE FUNCTION apply_entry() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path FROM CURRENT AS $$
BEGIN
 IF NOT EXISTS (SELECT FROM ledger_transactions WHERE id=NEW.txn_id AND posting_xid=pg_current_xact_id()) THEN
   RAISE EXCEPTION 'closed posting';
 END IF;
 UPDATE accounts SET balance_minor=balance_minor+NEW.delta_minor WHERE id=NEW.account_id AND currency=NEW.currency;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing account'; END IF;
 RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION apply_entry() FROM PUBLIC;
CREATE TRIGGER apply_snapshot AFTER INSERT ON ledger_entries FOR EACH ROW EXECUTE FUNCTION apply_entry();

CREATE FUNCTION check_posting() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE posting uuid; original uuid;
BEGIN
 IF TG_TABLE_NAME='ledger_transactions' THEN posting:=NEW.id; ELSE posting:=NEW.txn_id; END IF;
 SELECT reversal_of INTO original FROM ledger_transactions WHERE id=posting;
 IF NOT EXISTS (SELECT FROM ledger_entries WHERE txn_id=posting HAVING count(*)>=2 AND sum(delta_minor)=0) THEN
   RAISE EXCEPTION 'unbalanced posting' USING ERRCODE='23514';
 END IF;
 IF original IS NOT NULL AND (
    EXISTS(SELECT FROM ledger_transactions WHERE id=original AND kind='reversal')
    OR EXISTS(SELECT account_id FROM ledger_entries WHERE txn_id IN (posting,original)
              GROUP BY account_id HAVING count(*)<>2 OR sum(delta_minor)<>0)
 ) THEN RAISE EXCEPTION 'invalid reversal' USING ERRCODE='23514'; END IF;
 RETURN NULL;
END;
$$;
CREATE CONSTRAINT TRIGGER balanced_transaction AFTER INSERT ON ledger_transactions
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_posting();
CREATE CONSTRAINT TRIGGER balanced_entry AFTER INSERT ON ledger_entries
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_posting();

ALTER TABLE orders DROP CONSTRAINT orders_kind_check, DROP CONSTRAINT orders_pay_state_check,
 DROP CONSTRAINT orders_settled_payment_id_check, ALTER COLUMN quote_id DROP NOT NULL,
 ADD CHECK ((kind='purchase' AND quote_id IS NOT NULL) OR
            (kind='topup' AND quote_id IS NULL AND amount_minor>0 AND delivery_state='not_required')),
 ADD CHECK (pay_state IN ('unpaid','cancelled','expired','paid','refunded')),
 ADD CHECK ((pay_state IN ('paid','refunded'))=(settled_payment_id IS NOT NULL)),
 ADD UNIQUE(id,kind,currency,amount_minor);
ALTER TABLE order_items ALTER COLUMN product_id DROP NOT NULL, ALTER COLUMN mapping_id DROP NOT NULL,
 ADD CHECK ((product_id IS NULL)=(mapping_id IS NULL));
CREATE OR REPLACE FUNCTION check_order_item() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
 IF NOT EXISTS (
   SELECT FROM orders o LEFT JOIN quotes q ON q.id=o.quote_id WHERE o.id=NEW.order_id AND
   ((o.kind='topup' AND NEW.product_id IS NULL AND NEW.mapping_id IS NULL
     AND NEW.snapshot=jsonb_build_object('name','演示充值','amountMinor',o.amount_minor::text,'currency',o.currency))
    OR (o.kind='purchase' AND q.product_id=NEW.product_id AND q.mapping_id=NEW.mapping_id AND q.snapshot=NEW.snapshot))
 ) THEN RAISE EXCEPTION 'item does not match order'; END IF;
 RETURN NEW;
END;
$$;

CREATE TABLE payments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  order_id uuid NOT NULL UNIQUE,
  kind text NOT NULL,
  channel_id text NOT NULL,
  attempt_no integer NOT NULL DEFAULT 1 CHECK (attempt_no>0),
  provider_txn uuid NOT NULL DEFAULT gen_random_uuid(),
  amount_minor bigint NOT NULL CHECK (amount_minor>=0),
  currency text NOT NULL,
  state text NOT NULL DEFAULT 'succeeded' CHECK (state='succeeded'),
  verified_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  txn_id uuid UNIQUE NOT NULL,
  FOREIGN KEY(txn_id,currency) REFERENCES ledger_transactions(id,currency) DEFERRABLE INITIALLY DEFERRED,
  FOREIGN KEY(order_id,kind,currency,amount_minor) REFERENCES orders(id,kind,currency,amount_minor),
  CHECK ((kind='topup' AND channel_id='demo') OR (kind='purchase' AND channel_id='balance')),
  UNIQUE(channel_id,provider_txn), UNIQUE(order_id,attempt_no), UNIQUE(order_id,id), UNIQUE(id,currency,amount_minor)
);
ALTER TABLE orders ADD FOREIGN KEY(id,settled_payment_id) REFERENCES payments(order_id,id);
CREATE TABLE refunds (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  refund_no text UNIQUE NOT NULL DEFAULT ('RF'||replace(gen_random_uuid()::text,'-','')),
  payment_id uuid UNIQUE NOT NULL,
  request_key text NOT NULL,
  actor uuid NOT NULL REFERENCES users,
  reason text NOT NULL CHECK (reason IN ('duplicate','undelivered','reconciliation','customer_request')),
  amount_minor bigint NOT NULL,
  currency text NOT NULL,
  state text NOT NULL DEFAULT 'succeeded' CHECK (state='succeeded'),
  txn_id uuid UNIQUE NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  UNIQUE(actor,request_key),
  FOREIGN KEY(payment_id,currency,amount_minor) REFERENCES payments(id,currency,amount_minor),
  FOREIGN KEY(txn_id,currency) REFERENCES ledger_transactions(id,currency)
);
CREATE TRIGGER immutable_payment BEFORE UPDATE OR DELETE OR TRUNCATE ON payments
 FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();
CREATE TRIGGER immutable_refund BEFORE UPDATE OR DELETE OR TRUNCATE ON refunds
 FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

CREATE TABLE outbox_events (
  event_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  type text NOT NULL CHECK (type IN ('wallet.credited','order.paid','order.refunded')),
  aggregate_id uuid NOT NULL REFERENCES orders,
  sequence bigint NOT NULL CHECK (sequence>0),
  txn_id uuid UNIQUE NOT NULL REFERENCES ledger_transactions,
  payload jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  UNIQUE(aggregate_id,sequence)
);
CREATE TABLE event_deliveries (
  event_id uuid REFERENCES outbox_events,
  subscriber text NOT NULL,
  state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','done','review')),
  attempts integer NOT NULL DEFAULT 0,
  confirmed_at timestamptz,
  PRIMARY KEY(event_id,subscriber)
);
CREATE TABLE jobs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind text NOT NULL,
  dedupe_key text NOT NULL,
  event_id uuid NOT NULL,
  subscriber text NOT NULL,
  run_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  lease_until timestamptz,
  lease_token bigint NOT NULL DEFAULT 0,
  attempts integer NOT NULL DEFAULT 0,
  status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','review')),
  last_error text NOT NULL DEFAULT '',
  UNIQUE(kind,dedupe_key),
  UNIQUE(event_id,subscriber),
  FOREIGN KEY(event_id,subscriber) REFERENCES event_deliveries,
  CHECK ((status='running')=(lease_until IS NOT NULL))
);
CREATE INDEX due_jobs ON jobs(run_at,id) WHERE status='queued';
CREATE INDEX expired_leases ON jobs(lease_until) WHERE status='running';
-- Local subscriber effects are inserted in the same transaction as the acknowledgement.
CREATE TABLE order_timeline (
  event_id uuid PRIMARY KEY REFERENCES outbox_events,
  order_id uuid NOT NULL REFERENCES orders,
  action text NOT NULL,
  occurred_at timestamptz NOT NULL
);
CREATE TABLE settlement_receipts (
  event_id uuid PRIMARY KEY REFERENCES outbox_events,
  txn_id uuid NOT NULL UNIQUE REFERENCES ledger_transactions,
  checked_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE reconciliation_runs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  currency text NOT NULL REFERENCES ledger_control,
  actor uuid NOT NULL REFERENCES users,
  request_id uuid UNIQUE NOT NULL,
  checked_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  differences jsonb NOT NULL CHECK (jsonb_typeof(differences)='array')
);
CREATE INDEX recent_reconciliation ON reconciliation_runs(checked_at DESC);
INSERT INTO permissions(code,name) VALUES ('ledger.reconcile','核对资金差异'),('outbox.read','查询任务队列');
INSERT INTO role_permissions(role_id,permission_id)
 SELECT r.id,p.id FROM roles r CROSS JOIN permissions p
 WHERE r.code IN ('owner','finance') AND p.code IN ('ledger.reconcile','outbox.read');
