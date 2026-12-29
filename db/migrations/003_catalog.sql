CREATE TABLE products (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  sku text UNIQUE NOT NULL CHECK (sku ~ '^[A-Z0-9][A-Z0-9._-]{0,47}$'),
  name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 96),
  status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published','offline','archived')),
  options_schema jsonb NOT NULL CHECK (jsonb_typeof(options_schema)='object'),
  purchase_limit integer NOT NULL CHECK (purchase_limit BETWEEN 0 AND 1000000),
  version bigint NOT NULL DEFAULT 1 CHECK (version>0),
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX available_products ON products(status,created_at DESC);
CREATE TABLE product_prices (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  product_id uuid NOT NULL REFERENCES products,
  cycle text NOT NULL CHECK (cycle IN ('month','quarter','year')),
  amount_minor bigint NOT NULL CHECK (amount_minor>=0),
  renew_minor bigint NOT NULL CHECK (renew_minor>=0),
  currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  revision integer NOT NULL CHECK (revision>0),
  valid_from timestamptz NOT NULL DEFAULT clock_timestamp(),
  UNIQUE(product_id,cycle,currency,revision),
  UNIQUE(product_id,id,currency,amount_minor,renew_minor)
);
CREATE FUNCTION check_currency() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.currency IS DISTINCT FROM (SELECT value FROM site_settings WHERE key='currency') THEN
   RAISE EXCEPTION 'wrong settlement currency';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER site_price BEFORE INSERT ON product_prices FOR EACH ROW EXECUTE FUNCTION check_currency();

-- These accounts have no network endpoints or credentials in the catalog phase.
CREATE TABLE upstream_accounts (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name text UNIQUE NOT NULL CHECK (char_length(name) BETWEEN 1 AND 64),
  plugin_id text NOT NULL DEFAULT 'placeholder',
  endpoint_id text,
  secret_ref uuid,
  status text NOT NULL CHECK (status IN ('enabled','disabled')),
  version bigint NOT NULL DEFAULT 1 CHECK (version>0)
);
CREATE TABLE product_mappings (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  product_id uuid NOT NULL REFERENCES products,
  account_id uuid NOT NULL REFERENCES upstream_accounts,
  remote_sku text NOT NULL CHECK (char_length(remote_sku) BETWEEN 1 AND 96),
  option_map jsonb NOT NULL CHECK (jsonb_typeof(option_map)='object'),
  revision integer NOT NULL CHECK (revision>0),
  UNIQUE(product_id,revision),
  UNIQUE(product_id,id)
);
CREATE TABLE quotes (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users,
  product_id uuid NOT NULL REFERENCES products,
  price_id uuid NOT NULL,
  currency text NOT NULL,
  amount_minor bigint NOT NULL,
  renew_minor bigint NOT NULL,
  mapping_id uuid NOT NULL,
  snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot)='object'),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  expires_at timestamptz NOT NULL,
  CHECK ((snapshot->'amountMinor') IS NOT DISTINCT FROM to_jsonb(amount_minor::text)
     AND (snapshot->'renewMinor') IS NOT DISTINCT FROM to_jsonb(renew_minor::text)
     AND (snapshot->'currency') IS NOT DISTINCT FROM to_jsonb(currency)),
  FOREIGN KEY(product_id,price_id,currency,amount_minor,renew_minor)
    REFERENCES product_prices(product_id,id,currency,amount_minor,renew_minor),
  FOREIGN KEY(product_id,mapping_id) REFERENCES product_mappings(product_id,id),
  UNIQUE(user_id,id,currency,amount_minor)
);
CREATE INDEX quotes_by_expiry ON quotes(expires_at);
CREATE TABLE orders (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  order_no text UNIQUE NOT NULL DEFAULT ('DS'||upper(replace(gen_random_uuid()::text,'-',''))),
  user_id uuid NOT NULL REFERENCES users,
  quote_id uuid UNIQUE NOT NULL,
  kind text NOT NULL DEFAULT 'purchase' CHECK (kind='purchase'),
  amount_minor bigint NOT NULL CHECK (amount_minor>=0),
  currency text NOT NULL,
  pay_state text NOT NULL DEFAULT 'unpaid' CHECK (pay_state IN ('unpaid','cancelled','expired')),
  delivery_state text NOT NULL DEFAULT 'waiting' CHECK (delivery_state IN ('waiting','not_required')),
  settled_payment_id uuid UNIQUE CHECK (settled_payment_id IS NULL),
  version bigint NOT NULL DEFAULT 1 CHECK (version>0),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  expires_at timestamptz NOT NULL DEFAULT clock_timestamp()+interval '30 minutes',
  FOREIGN KEY(user_id,quote_id,currency,amount_minor) REFERENCES quotes(user_id,id,currency,amount_minor)
);

CREATE INDEX user_orders ON orders(user_id,created_at DESC);
CREATE INDEX orders_by_state ON orders(pay_state,created_at DESC);
CREATE TABLE order_items (
  order_id uuid PRIMARY KEY REFERENCES orders,
  product_id uuid NOT NULL REFERENCES products,
  quantity integer NOT NULL DEFAULT 1 CHECK (quantity=1),
  target_service_id uuid,
  snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot)='object'),
  mapping_id uuid NOT NULL,
  FOREIGN KEY(product_id,mapping_id) REFERENCES product_mappings(product_id,id)
);
CREATE FUNCTION check_order_item() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NOT EXISTS (
   SELECT FROM orders o JOIN quotes q ON q.id=o.quote_id
   WHERE o.id=NEW.order_id AND q.product_id=NEW.product_id
     AND q.mapping_id=NEW.mapping_id AND q.snapshot=NEW.snapshot
 ) THEN
   RAISE EXCEPTION 'item does not match confirmed quote';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER quoted_item BEFORE INSERT ON order_items FOR EACH ROW EXECUTE FUNCTION check_order_item();
-- The reverse reference checks that the single line exists at commit time.
ALTER TABLE orders ADD FOREIGN KEY(id) REFERENCES order_items(order_id) DEFERRABLE INITIALLY DEFERRED;
CREATE TABLE idempotency_keys (
  principal uuid NOT NULL REFERENCES users,
  action text NOT NULL,
  key text NOT NULL CHECK (char_length(key) BETWEEN 1 AND 128),
  request_digest bytea NOT NULL CHECK (octet_length(request_digest)=32),
  result_ref uuid NOT NULL REFERENCES orders,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(principal,action,key)
);
CREATE TABLE payment_channels (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  plugin_id text NOT NULL,
  account_ref text NOT NULL,
  status text NOT NULL DEFAULT 'disabled' CHECK (status IN ('disabled','enabled')),
  UNIQUE(plugin_id,account_ref)
);
CREATE FUNCTION reject_revision_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'immutable revision or order item';
END;
$$;
CREATE TRIGGER immutable_price BEFORE UPDATE OR DELETE OR TRUNCATE ON product_prices
 FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();
CREATE TRIGGER immutable_mapping BEFORE UPDATE OR DELETE OR TRUNCATE ON product_mappings
 FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();
CREATE TRIGGER immutable_item BEFORE UPDATE OR DELETE OR TRUNCATE ON order_items
 FOR EACH STATEMENT EXECUTE FUNCTION reject_revision_change();

INSERT INTO permissions(code,name) VALUES
 ('shop.use','商城与本人订单'),('orders.read','查询后台订单'),('orders.cancel','取消未付订单');
INSERT INTO role_permissions(role_id,permission_id)
 SELECT r.id,p.id FROM roles r CROSS JOIN permissions p
 WHERE p.code='shop.use'
 OR (r.code IN ('owner','admin') AND p.code IN ('catalog.manage','orders.cancel'))
 OR (r.code IN ('owner','admin','finance','operations') AND p.code='orders.read')
 OR (r.code IN ('owner','admin','finance','operations') AND p.code='order.summary')
 ON CONFLICT DO NOTHING;
