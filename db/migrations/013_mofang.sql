ALTER TABLE upstream_accounts DROP CONSTRAINT upstream_accounts_plugin_check,
  ADD CONSTRAINT upstream_accounts_plugin_check CHECK (
    plugin_id IN ('placeholder','mock','generic-rest','mofang-finance','mofang-v10')
    OR plugin_id ~ '^[a-z][a-z0-9-]{0,31}(\.[a-z][a-z0-9-]{0,31}){1,6}$'
  );
