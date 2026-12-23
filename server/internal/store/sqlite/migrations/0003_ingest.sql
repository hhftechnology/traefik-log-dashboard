-- Ingestion progress, committed in the same transaction as the data each
-- batch writes. No foreign key to agents: progress outlives a removed
-- agent's registration until retention prunes it.

CREATE TABLE ingest_progress (
  agent_id TEXT NOT NULL,
  source TEXT NOT NULL,
  generation INTEGER NOT NULL CHECK (generation >= 1),
  "offset" INTEGER NOT NULL CHECK ("offset" >= 0),
  seq INTEGER NOT NULL CHECK (seq >= 0),
  updated_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, source)
);

-- The agent cursor each agent's ingestion resumes from.
CREATE TABLE ingest_cursors (
  agent_id TEXT PRIMARY KEY,
  cursor TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE ingest_gaps (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  agent_id TEXT NOT NULL,
  source TEXT NOT NULL,
  from_cursor TEXT NOT NULL,
  to_cursor TEXT NOT NULL,
  reason TEXT NOT NULL CHECK (reason IN ('rotated', 'truncated', 'source_missing', 'buffer_overflow', 'cursor_expired')),
  first_at TEXT NOT NULL,
  last_at TEXT NOT NULL
);

CREATE INDEX ingest_gaps_agent ON ingest_gaps (agent_id, id);
