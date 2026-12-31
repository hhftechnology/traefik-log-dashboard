-- Mirrors sqlite/migrations/0001_initial.sql. Times are TIMESTAMPTZ (UTC,
-- microseconds); tags, metrics and settings stay JSON text so both engines
-- return the same bytes. Identifiers sort with the C collation, as SQLite
-- compares text byte by byte.

CREATE TABLE store_identity (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  install_id TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE agents (
  id TEXT COLLATE "C" PRIMARY KEY,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  configured_url TEXT NOT NULL DEFAULT '',
  token TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL CHECK (source IN ('user', 'env')),
  location TEXT NOT NULL CHECK (location IN ('on-site', 'off-site')),
  number BIGINT NOT NULL UNIQUE,
  status TEXT NOT NULL DEFAULT 'checking',
  description TEXT NOT NULL DEFAULT '',
  tags TEXT NOT NULL DEFAULT '[]',
  last_seen TIMESTAMPTZ
);

CREATE TABLE agent_selections (
  user_id TEXT COLLATE "C" PRIMARY KEY,
  agent_id TEXT COLLATE "C" NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_agent_selections_agent_id ON agent_selections (agent_id);

CREATE TABLE alert_destinations (
  id TEXT COLLATE "C" PRIMARY KEY,
  name TEXT NOT NULL,
  type TEXT NOT NULL CHECK (type IN ('discord', 'telegram', 'webhook')),
  url TEXT NOT NULL,
  enabled BOOLEAN NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE alert_rules (
  id TEXT COLLATE "C" PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  enabled BOOLEAN NOT NULL,
  agent_id TEXT COLLATE "C" REFERENCES agents (id) ON DELETE SET NULL,
  trigger_type TEXT NOT NULL CHECK (trigger_type IN ('interval', 'threshold', 'daily_summary')),
  interval TEXT NOT NULL DEFAULT '',
  schedule_time_utc TEXT NOT NULL DEFAULT '',
  snapshot_window_minutes BIGINT NOT NULL,
  condition_operator TEXT NOT NULL CHECK (condition_operator IN ('any', 'all')),
  last_triggered_at TIMESTAMPTZ,
  last_evaluated_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_alert_rules_agent_id ON alert_rules (agent_id);

CREATE TABLE alert_rule_destinations (
  rule_id TEXT COLLATE "C" NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  destination_id TEXT COLLATE "C" NOT NULL REFERENCES alert_destinations (id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  PRIMARY KEY (rule_id, destination_id)
);

CREATE INDEX idx_alert_rule_destinations_destination_id ON alert_rule_destinations (destination_id);

CREATE TABLE alert_rule_parameters (
  rule_id TEXT COLLATE "C" NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  parameter TEXT NOT NULL,
  enabled BOOLEAN NOT NULL,
  limit_value BIGINT,
  threshold DOUBLE PRECISION,
  PRIMARY KEY (rule_id, position)
);

CREATE TABLE alert_delivery_history (
  id TEXT COLLATE "C" PRIMARY KEY,
  rule_id TEXT COLLATE "C" REFERENCES alert_rules (id) ON DELETE SET NULL,
  destination_id TEXT COLLATE "C" REFERENCES alert_destinations (id) ON DELETE SET NULL,
  agent_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('success', 'failed')),
  error_message TEXT NOT NULL DEFAULT '',
  payload TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_alert_delivery_history_created_at ON alert_delivery_history (created_at DESC);
CREATE INDEX idx_alert_delivery_history_rule_id ON alert_delivery_history (rule_id, created_at DESC);
CREATE INDEX idx_alert_delivery_history_destination_id ON alert_delivery_history (destination_id);

CREATE TABLE alert_metric_snapshots (
  id TEXT COLLATE "C" PRIMARY KEY,
  rule_id TEXT COLLATE "C" NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL DEFAULT '',
  metrics_json TEXT NOT NULL,
  window_start TIMESTAMPTZ NOT NULL,
  window_end TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_alert_metric_snapshots_expires_at ON alert_metric_snapshots (expires_at);
CREATE INDEX idx_alert_metric_snapshots_rule_id ON alert_metric_snapshots (rule_id, window_start DESC);

CREATE TABLE alert_threshold_state (
  rule_id TEXT COLLATE "C" NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  agent_id TEXT COLLATE "C" NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  breached BOOLEAN NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (rule_id, agent_id)
);

CREATE INDEX idx_alert_threshold_state_agent_id ON alert_threshold_state (agent_id);

CREATE TABLE settings (
  key TEXT COLLATE "C" PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);
