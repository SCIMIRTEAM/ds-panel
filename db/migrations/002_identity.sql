ALTER TABLE users
  ADD COLUMN display_name text NOT NULL DEFAULT '' CHECK (char_length(display_name)<=64),
  ADD COLUMN mfa_secret bytea,
  ADD COLUMN mfa_step bigint NOT NULL DEFAULT -1;
ALTER TABLE sessions ADD COLUMN reauthenticated_at timestamptz;

CREATE TABLE mfa_enrollments (
  user_id uuid PRIMARY KEY REFERENCES users,
  session_id uuid NOT NULL REFERENCES sessions,
  sealed bytea NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE TABLE mfa_recovery_codes (
  user_id uuid REFERENCES users,
  digest bytea NOT NULL CHECK (octet_length(digest)=32),
  PRIMARY KEY(user_id,digest)
);
CREATE TABLE login_challenges (
  digest bytea PRIMARY KEY CHECK (octet_length(digest)=32),
  user_id uuid NOT NULL REFERENCES users,
  auth_version bigint NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE INDEX challenges_by_expiry ON login_challenges(expires_at);
CREATE TABLE password_recoveries (
  user_id uuid PRIMARY KEY REFERENCES users,
  digest bytea UNIQUE NOT NULL CHECK (octet_length(digest)=32),
  auth_version bigint NOT NULL,
  issued_by uuid NOT NULL REFERENCES users,
  expires_at timestamptz NOT NULL
);
INSERT INTO site_settings(key,value) VALUES('registration','false');
CREATE VIEW registration_setting AS
 SELECT value,revision FROM site_settings WHERE key='registration' WITH LOCAL CHECK OPTION;

ALTER TABLE audit_logs ADD COLUMN subject uuid REFERENCES users,
 ADD COLUMN metadata jsonb NOT NULL DEFAULT '{}' CHECK(jsonb_typeof(metadata)='object');
CREATE INDEX audit_subject ON audit_logs(subject,occurred_at DESC);
CREATE INDEX audit_actor ON audit_logs(actor,occurred_at DESC);
CREATE INDEX audit_object ON audit_logs(target,occurred_at DESC);
CREATE INDEX audit_action ON audit_logs(action,occurred_at DESC);
CREATE INDEX audit_request ON audit_logs(request_id);
CREATE INDEX audit_recent ON audit_logs(occurred_at DESC);
CREATE FUNCTION reject_audit_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'audit records are immutable';
END;
$$;
CREATE TRIGGER immutable_audit BEFORE UPDATE OR DELETE OR TRUNCATE ON audit_logs
 FOR EACH STATEMENT EXECUTE FUNCTION reject_audit_change();

INSERT INTO permissions(code,name) VALUES
 ('account.write','维护本人账号'), ('activity.read','查看本人安全记录'),
 ('users.read','查询用户'), ('users.manage','管理普通账号'), ('roles.assign','分配业务角色'),
 ('audit.read','查看站点审计'), ('recovery.issue','人工恢复'), ('registration.manage','管理注册'),
 ('ledger.adjust','发起冲正校验'), ('refund.review','审核退款'), ('catalog.manage','管理商品'),
 ('delivery.read','查看交付记录'), ('order.summary','脱敏订单摘要'),
 ('extensions.manage','扩展授权'), ('channels.manage','渠道管理');
INSERT INTO role_permissions(role_id,permission_id)
 SELECT r.id,p.id FROM roles r CROSS JOIN permissions p
 WHERE r.code='owner' OR p.code IN ('account.read','account.write','activity.read')
 OR (r.code='admin' AND p.code IN ('users.read','users.manage','roles.assign','audit.read','recovery.issue','registration.manage'))
 OR (r.code='support' AND p.code='order.summary')
 OR (r.code='operations' AND p.code IN ('catalog.manage','delivery.read'))
 OR (r.code='finance' AND p.code IN ('ledger.adjust','refund.review'))
 ON CONFLICT DO NOTHING;
