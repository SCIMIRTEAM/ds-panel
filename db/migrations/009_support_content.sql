-- Stage 11: Support tickets, private attachments, announcements, audience scheduling and overview RBAC.

INSERT INTO permissions(code,name) VALUES
  ('ticket.use','提交与查看本人工单'),
  ('ticket.manage','分派与管理工单队列'),
  ('content.manage','管理公告与定时发布'),
  ('overview.read','查看管理概览')
ON CONFLICT (code) DO NOTHING;

INSERT INTO role_permissions(role_id,permission_id)
  SELECT r.id,p.id FROM roles r CROSS JOIN permissions p
  WHERE p.code='ticket.use'
    OR (r.code IN ('owner','admin','support') AND p.code IN ('ticket.reply','ticket.manage'))
    OR (r.code IN ('owner','admin','operations') AND p.code='content.manage')
    OR (r.code IN ('owner','admin','support','operations','finance') AND p.code='overview.read')
ON CONFLICT DO NOTHING;

CREATE TABLE tickets (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  ticket_no text UNIQUE NOT NULL,
  user_id uuid NOT NULL REFERENCES users(id),
  order_id uuid REFERENCES orders(id),
  service_id uuid REFERENCES services(id),
  assignee_id uuid REFERENCES users(id),
  category text NOT NULL DEFAULT 'general'
    CHECK (category IN ('general','billing','technical','abuse')),
  priority text NOT NULL DEFAULT 'normal'
    CHECK (priority IN ('low','normal','high','urgent')),
  subject text NOT NULL CHECK (char_length(btrim(subject)) BETWEEN 1 AND 160),
  state text NOT NULL DEFAULT 'open'
    CHECK (state IN ('open','pending_support','pending_user','closed')),
  closed_at timestamptz,
  closed_by uuid REFERENCES users(id),
  last_message_at timestamptz NOT NULL DEFAULT now(),
  last_public_message_at timestamptz NOT NULL DEFAULT now(),
  version bigint NOT NULL DEFAULT 1 CHECK (version>=1),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((state='closed') = (closed_at IS NOT NULL))
);

CREATE INDEX tickets_user_idx ON tickets(user_id,updated_at DESC,id DESC);
CREATE INDEX tickets_queue_idx ON tickets(state,assignee_id,updated_at DESC,id DESC);
CREATE INDEX tickets_assignee_idx ON tickets(assignee_id,state,updated_at DESC,id DESC);
CREATE INDEX tickets_priority_idx ON tickets(priority,state,updated_at DESC,id DESC);
CREATE INDEX tickets_order_idx ON tickets(order_id) WHERE order_id IS NOT NULL;
CREATE INDEX tickets_service_idx ON tickets(service_id) WHERE service_id IS NOT NULL;

CREATE FUNCTION guard_ticket_integrity() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    RAISE EXCEPTION 'tickets cannot be deleted';
  END IF;
  IF TG_OP = 'INSERT' THEN
    IF NEW.order_id IS NOT NULL AND NOT EXISTS (
      SELECT 1 FROM orders WHERE id=NEW.order_id AND user_id=NEW.user_id
    ) THEN
      RAISE EXCEPTION 'ticket order must belong to ticket owner';
    END IF;
    IF NEW.service_id IS NOT NULL AND NOT EXISTS (
      SELECT 1 FROM services WHERE id=NEW.service_id AND user_id=NEW.user_id
    ) THEN
      RAISE EXCEPTION 'ticket service must belong to ticket owner';
    END IF;
    RETURN NEW;
  END IF;
  IF NEW.user_id <> OLD.user_id OR NEW.ticket_no <> OLD.ticket_no
     OR NEW.order_id IS DISTINCT FROM OLD.order_id
     OR NEW.service_id IS DISTINCT FROM OLD.service_id THEN
    RAISE EXCEPTION 'ticket ownership and linked targets are immutable';
  END IF;
  RETURN NEW;
END;
$$;

CREATE TRIGGER tickets_guard
  BEFORE INSERT OR UPDATE OR DELETE ON tickets
  FOR EACH ROW EXECUTE FUNCTION guard_ticket_integrity();

CREATE TABLE ticket_messages (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  ticket_id uuid NOT NULL REFERENCES tickets(id),
  author_id uuid NOT NULL REFERENCES users(id),
  visibility text NOT NULL CHECK (visibility IN ('public','internal')),
  body text NOT NULL CHECK (char_length(btrim(body)) BETWEEN 1 AND 8000),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX ticket_messages_ticket_idx ON ticket_messages(ticket_id,created_at ASC,id ASC);
CREATE INDEX ticket_messages_public_idx ON ticket_messages(ticket_id,created_at ASC,id ASC)
  WHERE visibility='public';

CREATE FUNCTION guard_ticket_message_immutable() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
  RAISE EXCEPTION 'ticket messages are immutable';
END;
$$;

CREATE TRIGGER ticket_messages_immutable
  BEFORE UPDATE OR DELETE ON ticket_messages
  FOR EACH ROW EXECUTE FUNCTION guard_ticket_message_immutable();

CREATE TABLE attachments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  ticket_id uuid NOT NULL REFERENCES tickets(id),
  message_id uuid NOT NULL REFERENCES ticket_messages(id),
  uploader_id uuid NOT NULL REFERENCES users(id),
  filename text NOT NULL CHECK (char_length(btrim(filename)) BETWEEN 1 AND 180),
  storage_key text UNIQUE NOT NULL CHECK (storage_key ~ '^[a-f0-9]{64}$'),
  mime text NOT NULL CHECK (mime IN ('image/png','image/jpeg','image/webp','application/pdf','text/plain')),
  bytes bigint NOT NULL CHECK (bytes>0 AND bytes<=5242880),
  digest text NOT NULL CHECK (digest ~ '^[a-f0-9]{64}$'),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX attachments_message_idx ON attachments(message_id,created_at ASC,id ASC);
CREATE INDEX attachments_ticket_idx ON attachments(ticket_id,created_at ASC,id ASC);

CREATE FUNCTION guard_attachment_integrity() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
  IF TG_OP = 'INSERT' THEN
    IF NOT EXISTS (
      SELECT 1 FROM ticket_messages WHERE id=NEW.message_id AND ticket_id=NEW.ticket_id
    ) THEN
      RAISE EXCEPTION 'attachment message must belong to ticket';
    END IF;
    RETURN NEW;
  END IF;
  RAISE EXCEPTION 'attachments are immutable';
END;
$$;

CREATE TRIGGER attachments_guard
  BEFORE INSERT OR UPDATE OR DELETE ON attachments
  FOR EACH ROW EXECUTE FUNCTION guard_attachment_integrity();

CREATE TABLE announcements (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  title text NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 160),
  body text NOT NULL CHECK (char_length(btrim(body)) BETWEEN 1 AND 16000),
  audience text NOT NULL CHECK (audience IN ('public','authenticated')),
  state text NOT NULL DEFAULT 'draft'
    CHECK (state IN ('draft','scheduled','published','withdrawn','expired')),
  pinned boolean NOT NULL DEFAULT false,
  publish_at timestamptz,
  expire_at timestamptz,
  withdrawn_at timestamptz,
  author_id uuid NOT NULL REFERENCES users(id),
  updated_by uuid REFERENCES users(id),
  version bigint NOT NULL DEFAULT 1 CHECK (version>=1),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (expire_at IS NULL OR (publish_at IS NOT NULL AND expire_at > publish_at)),
  CHECK (state NOT IN ('scheduled','published') OR publish_at IS NOT NULL),
  CHECK ((state='withdrawn') = (withdrawn_at IS NOT NULL))
);

CREATE INDEX announcements_active_idx
  ON announcements(audience,pinned DESC,publish_at DESC,id DESC)
  WHERE state IN ('scheduled','published');
CREATE INDEX announcements_schedule_idx ON announcements(state,publish_at,expire_at);

CREATE FUNCTION guard_announcement_no_delete() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
  RAISE EXCEPTION 'announcements cannot be deleted';
END;
$$;

CREATE TRIGGER announcements_no_delete
  BEFORE DELETE ON announcements
  FOR EACH ROW EXECUTE FUNCTION guard_announcement_no_delete();
