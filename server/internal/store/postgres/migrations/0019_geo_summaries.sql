-- Mirrors sqlite/migrations/0019_geo_summaries.sql.

CREATE TABLE geo_summary_minute (
  agent_id TEXT COLLATE "C" NOT NULL,
  start_ms BIGINT NOT NULL CHECK (start_ms % 60000 = 0),
  requests BIGINT NOT NULL CHECK (requests >= 0),
  payload BYTEA NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
);

CREATE TABLE geo_summary_hour (
  agent_id TEXT COLLATE "C" NOT NULL,
  start_ms BIGINT NOT NULL CHECK (start_ms % 3600000 = 0),
  requests BIGINT NOT NULL CHECK (requests >= 0),
  payload BYTEA NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
);

CREATE TABLE geo_summary_day (
  agent_id TEXT COLLATE "C" NOT NULL,
  start_ms BIGINT NOT NULL CHECK (start_ms % 86400000 = 0),
  requests BIGINT NOT NULL CHECK (requests >= 0),
  payload BYTEA NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
);

CREATE TABLE geo_summary_coverage (
  agent_id TEXT COLLATE "C" NOT NULL,
  from_ms BIGINT NOT NULL,
  to_ms BIGINT NOT NULL CHECK (to_ms >= from_ms),
  PRIMARY KEY (agent_id, from_ms)
);

CREATE TABLE geo_summary_prune (
  target TEXT COLLATE "C" PRIMARY KEY CHECK (target IN ('minute', 'hour', 'day', 'coverage')),
  agent_id TEXT COLLATE "C" NOT NULL,
  deleted BIGINT NOT NULL CHECK (deleted >= 0),
  finished_ms BIGINT,
  updated_at TIMESTAMPTZ NOT NULL
);
