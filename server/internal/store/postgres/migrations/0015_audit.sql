-- Mirrors sqlite/migrations/0015_audit.sql. Append-only: a trigger refuses
-- every UPDATE. An operator can also deny the application's role UPDATE
-- on the table (REVOKE UPDATE ON audit_events FROM <role>); the server
-- never needs it.
CREATE TABLE audit_events (
  id TEXT COLLATE "C" PRIMARY KEY,
  at TIMESTAMPTZ NOT NULL,
  actor_kind TEXT COLLATE "C" NOT NULL,
  actor_id TEXT COLLATE "C",
  action TEXT COLLATE "C" NOT NULL,
  target_kind TEXT COLLATE "C",
  target_id TEXT COLLATE "C",
  outcome TEXT COLLATE "C" NOT NULL CHECK (outcome IN ('success', 'failure')),
  request_id TEXT COLLATE "C",
  ip_prefix TEXT COLLATE "C",
  details JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(details) = 'object')
);

CREATE INDEX idx_audit_events_at ON audit_events (at, id);
CREATE INDEX idx_audit_events_actor_at ON audit_events (actor_id, at);

CREATE FUNCTION audit_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'audit events are append-only' USING ERRCODE = 'restrict_violation';
END;
$$;

CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
  FOR EACH ROW EXECUTE FUNCTION audit_events_append_only();
