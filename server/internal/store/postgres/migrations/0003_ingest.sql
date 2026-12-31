-- Mirrors sqlite/migrations/0003_ingest.sql.

CREATE TABLE ingest_progress (
  agent_id TEXT COLLATE "C" NOT NULL,
  source TEXT COLLATE "C" NOT NULL,
  generation BIGINT NOT NULL CHECK (generation >= 1),
  "offset" BIGINT NOT NULL CHECK ("offset" >= 0),
  seq BIGINT NOT NULL CHECK (seq >= 0),
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, source)
);

CREATE TABLE ingest_cursors (
  agent_id TEXT COLLATE "C" PRIMARY KEY,
  cursor TEXT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE ingest_gaps (
  id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agent_id TEXT COLLATE "C" NOT NULL,
  source TEXT COLLATE "C" NOT NULL,
  from_cursor TEXT NOT NULL,
  to_cursor TEXT NOT NULL,
  reason TEXT NOT NULL CHECK (reason IN ('rotated', 'truncated', 'source_missing', 'buffer_overflow', 'cursor_expired')),
  first_at TIMESTAMPTZ NOT NULL,
  last_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX ingest_gaps_agent ON ingest_gaps (agent_id, id);
