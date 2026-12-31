ALTER TABLE services
  ADD COLUMN ip text NOT NULL DEFAULT '' CHECK (char_length(ip)<=128),
  ADD COLUMN ips text[] NOT NULL DEFAULT '{}',
  ADD COLUMN remote_detail jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(remote_detail)='object'),
  ADD COLUMN power_status text NOT NULL DEFAULT '' CHECK (char_length(power_status)<=32),
  ADD COLUMN power_task text NOT NULL DEFAULT '' CHECK (char_length(power_task)<=64),
  ADD COLUMN power_des text NOT NULL DEFAULT '' CHECK (char_length(power_des)<=256),
  ADD COLUMN power_updated_at timestamptz,
  ADD COLUMN last_sync_error text NOT NULL DEFAULT '' CHECK (char_length(last_sync_error)<=256),
  ADD COLUMN last_sync_result text NOT NULL DEFAULT '' CHECK (last_sync_result IN ('','ok','failed','stale','mismatch'));

ALTER TABLE service_operations DROP CONSTRAINT service_operations_action_check,
  ADD CONSTRAINT service_operations_action_check CHECK (
    action IN ('provision','renew','suspend','resume','terminate','power','reinstall','password')
  );

ALTER TABLE upstream_accounts
  ADD COLUMN last_sync_at timestamptz,
  ADD COLUMN next_sync_at timestamptz,
  ADD COLUMN last_sync_status text NOT NULL DEFAULT '' CHECK (last_sync_status IN ('','running','ok','failed')),
  ADD COLUMN last_sync_error text NOT NULL DEFAULT '' CHECK (char_length(last_sync_error)<=256);

UPDATE upstream_accounts SET next_sync_at=clock_timestamp() WHERE next_sync_at IS NULL;

ALTER TABLE mock_operations DROP CONSTRAINT mock_operations_action_check,
  ADD CONSTRAINT mock_operations_action_check CHECK (
    action IN ('provision','renew','suspend','resume','terminate','power','reinstall','password')
  );

ALTER TABLE mock_instances
  ADD COLUMN power_state text NOT NULL DEFAULT 'on' CHECK (power_state IN ('on','off','suspend','rescue','waiting','process','unknown')),
  ADD COLUMN username text NOT NULL DEFAULT 'root' CHECK (char_length(username)<=64),
  ADD COLUMN ssh_port integer NOT NULL DEFAULT 22 CHECK (ssh_port BETWEEN 1 AND 65535),
  ADD COLUMN os_name text NOT NULL DEFAULT 'Ubuntu 24.04' CHECK (char_length(os_name)<=128),
  ADD COLUMN login_password text NOT NULL DEFAULT 'DemoPass#2026' CHECK (char_length(login_password)<=256);

UPDATE mock_instances SET login_password='DemoPass#2026' WHERE login_password='';

CREATE TABLE worker_checkpoints (
  name text PRIMARY KEY CHECK (char_length(name) BETWEEN 1 AND 64),
  last_run_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  next_run_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
