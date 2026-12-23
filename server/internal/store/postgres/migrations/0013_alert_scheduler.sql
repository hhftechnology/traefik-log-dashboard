-- Mirrors sqlite/migrations/0013_alert_scheduler.sql: the alert scheduler
-- (T13.1). Window times are Unix milliseconds, 0 meaning never, so a
-- commit can compare them exactly on both engines.

CREATE TABLE alert_rule_state (
  rule_id TEXT COLLATE "C" NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  agent_id TEXT COLLATE "C" NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  status TEXT NOT NULL CHECK (status IN ('ok', 'breached', 'unknown', 'skipped', 'reported')),
  since_ms BIGINT NOT NULL DEFAULT 0,
  window_end_ms BIGINT NOT NULL,
  fired_window_end_ms BIGINT NOT NULL DEFAULT 0,
  reason TEXT NOT NULL DEFAULT '',
  skipped BIGINT NOT NULL DEFAULT 0 CHECK (skipped >= 0),
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (rule_id, agent_id)
);

CREATE INDEX idx_alert_rule_state_agent_id ON alert_rule_state (agent_id);

CREATE TABLE alert_events (
  id TEXT COLLATE "C" PRIMARY KEY,
  rule_id TEXT COLLATE "C" REFERENCES alert_rules (id) ON DELETE SET NULL,
  rule_name TEXT NOT NULL,
  agent_id TEXT COLLATE "C" NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('interval', 'threshold', 'daily_summary')),
  window_start_ms BIGINT NOT NULL,
  window_end_ms BIGINT NOT NULL,
  complete BOOLEAN NOT NULL,
  payload TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL,
  origin_rule_id TEXT COLLATE "C" NOT NULL,
  UNIQUE (origin_rule_id, agent_id, window_end_ms)
);

CREATE INDEX idx_alert_events_rule_id ON alert_events (rule_id, window_end_ms);
CREATE INDEX idx_alert_events_created_at ON alert_events (created_at);

CREATE TABLE alert_runs (
  id TEXT COLLATE "C" PRIMARY KEY,
  rule_ids TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
  active SMALLINT UNIQUE CHECK (active = 1),
  queued_at TIMESTAMPTZ NOT NULL,
  started_at TIMESTAMPTZ,
  finished_at TIMESTAMPTZ,
  triggered BIGINT,
  error TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_alert_runs_queued_at ON alert_runs (queued_at);

CREATE TABLE scheduler_lease (
  name TEXT COLLATE "C" PRIMARY KEY,
  holder TEXT COLLATE "C" NOT NULL,
  expires_ms BIGINT NOT NULL
);
