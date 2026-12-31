-- The opt-in raw archive (T12.4): one row per archived request, with only
-- the redacted fields the archive keeps (never headers, the user agent or
-- query string values), and each agent's record and byte count, kept in
-- the same transaction as every insert and delete. IDs are never reused
-- (AUTOINCREMENT), so a purge can delete everything up to one ID and a
-- page cursor never lands on another record.

CREATE TABLE archive_records (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  agent_id TEXT NOT NULL,
  time_ms INTEGER NOT NULL,
  client_ip TEXT,
  method TEXT,
  host TEXT,
  path TEXT,
  query TEXT,
  status INTEGER,
  duration_ms INTEGER,
  size_bytes INTEGER,
  service TEXT,
  router TEXT,
  entry_point TEXT,
  bytes INTEGER NOT NULL CHECK (bytes > 0)
);

-- Search pages one agent newest first; cleanup deletes the oldest first.
CREATE INDEX archive_records_agent_time ON archive_records (agent_id, time_ms, id);
CREATE INDEX archive_records_time ON archive_records (time_ms, id);

CREATE TABLE archive_usage (
  agent_id TEXT PRIMARY KEY,
  records INTEGER NOT NULL CHECK (records >= 0),
  bytes INTEGER NOT NULL CHECK (bytes >= 0)
) WITHOUT ROWID;
