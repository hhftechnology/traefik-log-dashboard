-- Geography breakdown summaries (geo.Place by service and router, regions
-- and cities). Same layout as the request summaries of 0007 and 0009, in
-- tables of their own so other queries never read them. The layout of the
-- existing tables does not change. Like every migration, this one moves
-- the schema version past what an older release knows, so that release
-- refuses the database: back up before upgrading to be able to go back.

CREATE TABLE geo_summary_minute (
  agent_id TEXT NOT NULL,
  start_ms INTEGER NOT NULL CHECK (start_ms % 60000 = 0),
  requests INTEGER NOT NULL CHECK (requests >= 0),
  payload BLOB NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
) WITHOUT ROWID;

CREATE TABLE geo_summary_hour (
  agent_id TEXT NOT NULL,
  start_ms INTEGER NOT NULL CHECK (start_ms % 3600000 = 0),
  requests INTEGER NOT NULL CHECK (requests >= 0),
  payload BLOB NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
) WITHOUT ROWID;

CREATE TABLE geo_summary_day (
  agent_id TEXT NOT NULL,
  start_ms INTEGER NOT NULL CHECK (start_ms % 86400000 = 0),
  requests INTEGER NOT NULL CHECK (requests >= 0),
  payload BLOB NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
) WITHOUT ROWID;

-- Stretches of time during which geography breakdown was collected, so a
-- range before it reads as not collected rather than zero.
CREATE TABLE geo_summary_coverage (
  agent_id TEXT NOT NULL,
  from_ms INTEGER NOT NULL,
  to_ms INTEGER NOT NULL CHECK (to_ms >= from_ms),
  PRIMARY KEY (agent_id, from_ms)
) WITHOUT ROWID;

CREATE TABLE geo_summary_prune (
  target TEXT PRIMARY KEY CHECK (target IN ('minute', 'hour', 'day', 'coverage')),
  agent_id TEXT NOT NULL,
  deleted INTEGER NOT NULL CHECK (deleted >= 0),
  finished_ms INTEGER,
  updated_at TEXT NOT NULL
) WITHOUT ROWID;
