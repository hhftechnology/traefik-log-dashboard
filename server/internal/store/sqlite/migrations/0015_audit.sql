-- Audit log (T09.7): who did what, to what, when and with what outcome.
-- Append-only: rows are never changed, and leave only by age (pruning).
-- details is a JSON object of typed fields; it never holds a secret.
CREATE TABLE audit_events (
  id TEXT PRIMARY KEY,
  at TEXT NOT NULL,
  actor_kind TEXT NOT NULL,
  actor_id TEXT,
  action TEXT NOT NULL,
  target_kind TEXT,
  target_id TEXT,
  outcome TEXT NOT NULL CHECK (outcome IN ('success', 'failure')),
  request_id TEXT,
  ip_prefix TEXT,
  details TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(details))
);

CREATE INDEX idx_audit_events_at ON audit_events (at, id);
CREATE INDEX idx_audit_events_actor_at ON audit_events (actor_id, at);

CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
BEGIN
  SELECT RAISE(ABORT, 'audit events are append-only');
END;
