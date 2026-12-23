-- Mirrors sqlite/migrations/0009_retention.sql.

CREATE TABLE summary_prune (
  target TEXT COLLATE "C" PRIMARY KEY CHECK (target IN ('minute', 'hour', 'day', 'coverage')),
  agent_id TEXT COLLATE "C" NOT NULL,
  deleted BIGINT NOT NULL CHECK (deleted >= 0),
  finished_ms BIGINT,
  updated_at TIMESTAMPTZ NOT NULL
);
