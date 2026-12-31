-- v4 dashboard state, ported from the v3 agents, selected_agent and alert_*
-- tables. Times are UTC text with microseconds; tags are a JSON array.

CREATE TABLE store_identity (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  install_id TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE agents (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  configured_url TEXT NOT NULL DEFAULT '',
  token TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL CHECK (source IN ('user', 'env')),
  location TEXT NOT NULL CHECK (location IN ('on-site', 'off-site')),
  number INTEGER NOT NULL UNIQUE,
  status TEXT NOT NULL DEFAULT 'checking',
  description TEXT NOT NULL DEFAULT '',
  tags TEXT NOT NULL DEFAULT '[]',
  last_seen TEXT
);

CREATE TABLE agent_selections (
  user_id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  updated_at TEXT NOT NULL
);

CREATE INDEX idx_agent_selections_agent_id ON agent_selections (agent_id);

CREATE TABLE alert_destinations (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  type TEXT NOT NULL CHECK (type IN ('discord', 'telegram', 'webhook')),
  url TEXT NOT NULL,
  enabled INTEGER NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE alert_rules (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL,
  agent_id TEXT REFERENCES agents (id) ON DELETE SET NULL,
  trigger_type TEXT NOT NULL CHECK (trigger_type IN ('interval', 'threshold', 'daily_summary')),
  interval TEXT NOT NULL DEFAULT '',
  schedule_time_utc TEXT NOT NULL DEFAULT '',
  snapshot_window_minutes INTEGER NOT NULL,
  condition_operator TEXT NOT NULL CHECK (condition_operator IN ('any', 'all')),
  last_triggered_at TEXT,
  last_evaluated_at TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE INDEX idx_alert_rules_agent_id ON alert_rules (agent_id);

CREATE TABLE alert_rule_destinations (
  rule_id TEXT NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  destination_id TEXT NOT NULL REFERENCES alert_destinations (id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  PRIMARY KEY (rule_id, destination_id)
);

CREATE INDEX idx_alert_rule_destinations_destination_id ON alert_rule_destinations (destination_id);

CREATE TABLE alert_rule_parameters (
  rule_id TEXT NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  parameter TEXT NOT NULL,
  enabled INTEGER NOT NULL,
  limit_value INTEGER,
  threshold REAL,
  PRIMARY KEY (rule_id, position)
);

CREATE TABLE alert_delivery_history (
  id TEXT PRIMARY KEY,
  rule_id TEXT REFERENCES alert_rules (id) ON DELETE SET NULL,
  destination_id TEXT REFERENCES alert_destinations (id) ON DELETE SET NULL,
  agent_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('success', 'failed')),
  error_message TEXT NOT NULL DEFAULT '',
  payload TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE INDEX idx_alert_delivery_history_created_at ON alert_delivery_history (created_at DESC);
CREATE INDEX idx_alert_delivery_history_rule_id ON alert_delivery_history (rule_id, created_at DESC);
CREATE INDEX idx_alert_delivery_history_destination_id ON alert_delivery_history (destination_id);

CREATE TABLE alert_metric_snapshots (
  id TEXT PRIMARY KEY,
  rule_id TEXT NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL DEFAULT '',
  metrics_json TEXT NOT NULL,
  window_start TEXT NOT NULL,
  window_end TEXT NOT NULL,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL
);

CREATE INDEX idx_alert_metric_snapshots_expires_at ON alert_metric_snapshots (expires_at);
CREATE INDEX idx_alert_metric_snapshots_rule_id ON alert_metric_snapshots (rule_id, window_start DESC);

CREATE TABLE alert_threshold_state (
  rule_id TEXT NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  breached INTEGER NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (rule_id, agent_id)
);

CREATE INDEX idx_alert_threshold_state_agent_id ON alert_threshold_state (agent_id);

CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
