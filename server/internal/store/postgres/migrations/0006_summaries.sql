-- Mirrors sqlite/migrations/0006_summaries.sql.

CREATE TABLE summary_minute (
  agent_id TEXT COLLATE "C" NOT NULL,
  start_ms BIGINT NOT NULL CHECK (start_ms % 60000 = 0),
  requests BIGINT NOT NULL CHECK (requests >= 0),
  payload BYTEA NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
);

CREATE TABLE summary_hour (
  agent_id TEXT COLLATE "C" NOT NULL,
  start_ms BIGINT NOT NULL CHECK (start_ms % 3600000 = 0),
  requests BIGINT NOT NULL CHECK (requests >= 0),
  payload BYTEA NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
);

CREATE TABLE summary_day (
  agent_id TEXT COLLATE "C" NOT NULL,
  start_ms BIGINT NOT NULL CHECK (start_ms % 86400000 = 0),
  requests BIGINT NOT NULL CHECK (requests >= 0),
  payload BYTEA NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
);

CREATE TABLE summary_coverage (
  agent_id TEXT COLLATE "C" NOT NULL,
  from_ms BIGINT NOT NULL,
  to_ms BIGINT NOT NULL CHECK (to_ms >= from_ms),
  PRIMARY KEY (agent_id, from_ms)
);
