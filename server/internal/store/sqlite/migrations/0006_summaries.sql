-- Per-agent summaries of access records, one table per level. A row's
-- start is the bucket's start in Unix milliseconds (UTC); the payload is
-- the encoded summary and requests a copy of its request count. No
-- foreign key to agents: summaries outlive a removed agent's registration
-- until retention prunes them.

CREATE TABLE summary_minute (
  agent_id TEXT NOT NULL,
  start_ms INTEGER NOT NULL CHECK (start_ms % 60000 = 0),
  requests INTEGER NOT NULL CHECK (requests >= 0),
  payload BLOB NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
) WITHOUT ROWID;

CREATE TABLE summary_hour (
  agent_id TEXT NOT NULL,
  start_ms INTEGER NOT NULL CHECK (start_ms % 3600000 = 0),
  requests INTEGER NOT NULL CHECK (requests >= 0),
  payload BLOB NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
) WITHOUT ROWID;

CREATE TABLE summary_day (
  agent_id TEXT NOT NULL,
  start_ms INTEGER NOT NULL CHECK (start_ms % 86400000 = 0),
  requests INTEGER NOT NULL CHECK (requests >= 0),
  payload BLOB NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, start_ms)
) WITHOUT ROWID;

-- Stretches of time during which an agent's ingestion ran, so a bucket
-- with no input reads as missing rather than zero.
CREATE TABLE summary_coverage (
  agent_id TEXT NOT NULL,
  from_ms INTEGER NOT NULL,
  to_ms INTEGER NOT NULL CHECK (to_ms >= from_ms),
  PRIMARY KEY (agent_id, from_ms)
) WITHOUT ROWID;
