ALTER TABLE upstream_catalogs
  ADD COLUMN last_error_code text CHECK (last_error_code IS NULL OR last_error_code ~ '^[a-z0-9_]{1,40}$'),
  ADD COLUMN last_error_stage text CHECK (last_error_stage IS NULL OR last_error_stage IN ('login','groups','product_config','validate','save')),
  ADD COLUMN last_error_status integer CHECK (last_error_status IS NULL OR (last_error_status >= 0 AND last_error_status <= 999)),
  ADD COLUMN last_error_at timestamptz,
  ADD COLUMN last_error_version bigint;

ALTER TABLE catalog_sync_log
  ADD COLUMN error_code text CHECK (error_code IS NULL OR error_code ~ '^[a-z0-9_]{1,40}$'),
  ADD COLUMN error_stage text CHECK (error_stage IS NULL OR error_stage IN ('login','groups','product_config','validate','save')),
  ADD COLUMN error_status integer CHECK (error_status IS NULL OR (error_status >= 0 AND error_status <= 999));
