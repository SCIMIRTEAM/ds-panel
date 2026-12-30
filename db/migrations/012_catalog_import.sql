ALTER TABLE plugin_grants DROP CONSTRAINT plugin_grants_capability_check,
  ADD CHECK (capability IN (
    'upstream.lifecycle','upstream.catalog','http.request','credential.attach',
    'settings.read','kv.own','events.subscribe','ui.slot',
    'payment.checkout','payment.verify','payment.refund'
  ));

CREATE TABLE product_groups (
  name text PRIMARY KEY CHECK (char_length(name) BETWEEN 1 AND 64)
);

ALTER TABLE products
  ADD COLUMN group_name text REFERENCES product_groups,
  ADD COLUMN source_account uuid REFERENCES upstream_accounts,
  ADD COLUMN source_sku text,
  ADD COLUMN source_data jsonb,
  ADD COLUMN sold_out boolean NOT NULL DEFAULT false,
  ADD COLUMN cost_changed boolean NOT NULL DEFAULT false,
  ADD UNIQUE (source_account,source_sku),
  ADD CHECK ((source_account IS NULL) = (source_sku IS NULL)
         AND (source_account IS NULL) = (source_data IS NULL));

CREATE TABLE upstream_catalogs (
  account_id uuid PRIMARY KEY REFERENCES upstream_accounts,
  account_version bigint,
  revision uuid,
  fetched_at timestamptz,
  items jsonb,
  lease uuid,
  lease_until timestamptz,
  last_sync timestamptz
);
CREATE TABLE catalog_sync_log (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id uuid NOT NULL REFERENCES upstream_accounts,
  synced_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  scheduled boolean NOT NULL,
  success boolean NOT NULL,
  checked integer NOT NULL,
  changed integer NOT NULL,
  sold_out integer NOT NULL
);
CREATE INDEX catalog_sync_recent ON catalog_sync_log(account_id,synced_at DESC);
