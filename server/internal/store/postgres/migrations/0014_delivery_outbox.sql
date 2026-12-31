-- Mirrors sqlite/migrations/0014_delivery_outbox.sql: the durable
-- delivery outbox (T13.2), one item per alert event and destination,
-- written in the transaction that commits the event, and every send of
-- it. Times are Unix milliseconds so claims and sweeps compare them
-- exactly. Attempts keep a redacted error only: never a URL, token or
-- payload.

CREATE TABLE delivery_outbox (
  id TEXT COLLATE "C" PRIMARY KEY,
  event_id TEXT COLLATE "C" NOT NULL REFERENCES alert_events (id) ON DELETE CASCADE,
  -- The rule that raised the event, kept after the rule is deleted.
  rule_id TEXT COLLATE "C" NOT NULL,
  agent_id TEXT COLLATE "C" NOT NULL,
  window_end_ms BIGINT NOT NULL,
  -- No foreign key: a deleted destination leaves its items behind,
  -- cancelled by the next sweep.
  destination_id TEXT COLLATE "C" NOT NULL,
  idempotency_key TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL CHECK (state IN ('pending', 'in_flight', 'succeeded', 'failed_retryable',
    'failed_permanent', 'uncertain', 'cancelled')),
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  next_attempt_ms BIGINT NOT NULL,
  lease_owner TEXT NOT NULL DEFAULT '',
  lease_expires_ms BIGINT NOT NULL DEFAULT 0,
  sending BOOLEAN NOT NULL DEFAULT false,
  last_error TEXT NOT NULL DEFAULT '',
  created_ms BIGINT NOT NULL,
  updated_ms BIGINT NOT NULL,
  UNIQUE (rule_id, agent_id, window_end_ms, destination_id)
);

CREATE INDEX idx_delivery_outbox_due ON delivery_outbox (state, next_attempt_ms);
CREATE INDEX idx_delivery_outbox_event_id ON delivery_outbox (event_id);
CREATE INDEX idx_delivery_outbox_rule_id ON delivery_outbox (rule_id, created_ms);
-- At most one item in flight per destination, whatever the claimers do.
CREATE UNIQUE INDEX idx_delivery_outbox_one_in_flight ON delivery_outbox (destination_id)
  WHERE state = 'in_flight';

CREATE TABLE delivery_attempts (
  item_id TEXT COLLATE "C" NOT NULL REFERENCES delivery_outbox (id) ON DELETE CASCADE,
  attempt INTEGER NOT NULL CHECK (attempt >= 1),
  started_ms BIGINT NOT NULL,
  finished_ms BIGINT NOT NULL,
  outcome TEXT NOT NULL CHECK (outcome IN ('success', 'retryable', 'permanent', 'uncertain')),
  status_class TEXT NOT NULL,
  error TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (item_id, attempt)
);
