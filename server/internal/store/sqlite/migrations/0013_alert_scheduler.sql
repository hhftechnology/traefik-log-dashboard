-- The alert scheduler (T13.1): state per rule and agent, the events the
-- evaluations raise, manual runs and the lease that elects one scheduler
-- among processes sharing the store. Window times are Unix milliseconds,
-- 0 meaning never, so a commit can compare them exactly.

CREATE TABLE alert_rule_state (
  rule_id TEXT NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  status TEXT NOT NULL CHECK (status IN ('ok', 'breached', 'unknown', 'skipped', 'reported')),
  since_ms INTEGER NOT NULL DEFAULT 0,
  window_end_ms INTEGER NOT NULL,
  fired_window_end_ms INTEGER NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  skipped INTEGER NOT NULL DEFAULT 0 CHECK (skipped >= 0),
  updated_at TEXT NOT NULL,
  PRIMARY KEY (rule_id, agent_id)
);

CREATE INDEX idx_alert_rule_state_agent_id ON alert_rule_state (agent_id);

-- One event per rule, agent and window. The rule's name is kept so an
-- event outlives its rule.
CREATE TABLE alert_events (
  id TEXT PRIMARY KEY,
  rule_id TEXT REFERENCES alert_rules (id) ON DELETE SET NULL,
  rule_name TEXT NOT NULL,
  agent_id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('interval', 'threshold', 'daily_summary')),
  window_start_ms INTEGER NOT NULL,
  window_end_ms INTEGER NOT NULL,
  complete INTEGER NOT NULL,
  payload TEXT NOT NULL,
  created_at TEXT NOT NULL,
  -- The key a deleted rule leaves behind: its own ID.
  origin_rule_id TEXT NOT NULL,
  UNIQUE (origin_rule_id, agent_id, window_end_ms)
);

CREATE INDEX idx_alert_events_rule_id ON alert_events (rule_id, window_end_ms);
CREATE INDEX idx_alert_events_created_at ON alert_events (created_at);

-- active is 1 while a run is queued or running and NULL after, so the
-- unique index allows one active run at a time (decision P6).
CREATE TABLE alert_runs (
  id TEXT PRIMARY KEY,
  rule_ids TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
  active INTEGER UNIQUE CHECK (active = 1),
  queued_at TEXT NOT NULL,
  started_at TEXT,
  finished_at TEXT,
  triggered INTEGER,
  error TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_alert_runs_queued_at ON alert_runs (queued_at);

CREATE TABLE scheduler_lease (
  name TEXT PRIMARY KEY,
  holder TEXT NOT NULL,
  expires_ms INTEGER NOT NULL
);
