CREATE TABLE installation (
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  site_id uuid NOT NULL UNIQUE,
  install_id uuid NOT NULL UNIQUE,
  db_identity text NOT NULL,
  installed_at timestamptz NOT NULL,
  environment text NOT NULL CHECK (environment IN ('demo','production'))
);
CREATE TABLE schema_migrations (
  version integer PRIMARY KEY,
  checksum text NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE site_settings (
  key text PRIMARY KEY,
  value text NOT NULL,
  revision bigint NOT NULL DEFAULT 1
);
CREATE TABLE secrets (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  scope text UNIQUE NOT NULL,
  key_id uuid NOT NULL,
  nonce bytea NOT NULL,
  ciphertext bytea NOT NULL,
  rotated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE users (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email_norm text UNIQUE NOT NULL,
  password_hash text NOT NULL,
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  theme_mode text NOT NULL DEFAULT 'system' CHECK (theme_mode IN ('system','light','dark')),
  auth_version bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sessions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users,
  token_hash bytea UNIQUE NOT NULL CHECK (octet_length(token_hash)=32),
  auth_version bigint NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  revoked_at timestamptz
);
CREATE INDEX sessions_by_user ON sessions(user_id,expires_at);
CREATE TABLE roles (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code text UNIQUE NOT NULL,
  name text NOT NULL
);
CREATE TABLE permissions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code text UNIQUE NOT NULL,
  name text NOT NULL
);
CREATE TABLE user_roles (
  user_id uuid REFERENCES users,
  role_id uuid REFERENCES roles,
  PRIMARY KEY(user_id,role_id)
);
CREATE TABLE role_permissions (
  role_id uuid REFERENCES roles,
  permission_id uuid REFERENCES permissions,
  PRIMARY KEY(role_id,permission_id)
);
CREATE TABLE audit_logs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  actor uuid REFERENCES users,
  action text NOT NULL,
  target text NOT NULL,
  outcome text NOT NULL,
  request_id uuid NOT NULL,
  occurred_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO roles(code,name) VALUES
 ('user','用户'),('support','客服'),('operations','运营'),('finance','财务'),
 ('admin','管理员'),('owner','站点所有者');
INSERT INTO permissions(code,name) VALUES
 ('account.read','查看本人资料'),('ticket.reply','回复工单'),('service.manage','管理实例'),
 ('ledger.read','查看账务'),('site.manage','管理站点'),('owner.manage','管理所有者');
INSERT INTO role_permissions(role_id,permission_id)
 SELECT r.id,p.id FROM roles r CROSS JOIN permissions p
 WHERE r.code='owner' OR (r.code='admin' AND p.code<>'owner.manage')
 OR (r.code,p.code) IN (('user','account.read'),('support','ticket.reply'),
 ('operations','service.manage'),('finance','ledger.read'));
