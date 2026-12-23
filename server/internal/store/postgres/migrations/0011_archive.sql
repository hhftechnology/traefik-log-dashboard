-- Mirrors sqlite/migrations/0011_archive.sql. One plain table, not
-- partitioned by day: cleanup deletes by size as well as by age, so it
-- deletes rows either way, and seven days at most stay small enough for
-- the two indexes (decision recorded in the T12.4 evidence).

CREATE TABLE archive_records (
  id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agent_id TEXT COLLATE "C" NOT NULL,
  time_ms BIGINT NOT NULL,
  client_ip TEXT COLLATE "C",
  method TEXT COLLATE "C",
  host TEXT COLLATE "C",
  path TEXT COLLATE "C",
  query TEXT COLLATE "C",
  status BIGINT,
  duration_ms BIGINT,
  size_bytes BIGINT,
  service TEXT COLLATE "C",
  router TEXT COLLATE "C",
  entry_point TEXT COLLATE "C",
  bytes BIGINT NOT NULL CHECK (bytes > 0)
);

CREATE INDEX archive_records_agent_time ON archive_records (agent_id, time_ms, id);
CREATE INDEX archive_records_time ON archive_records (time_ms, id);

CREATE TABLE archive_usage (
  agent_id TEXT COLLATE "C" PRIMARY KEY,
  records BIGINT NOT NULL CHECK (records >= 0),
  bytes BIGINT NOT NULL CHECK (bytes >= 0)
);
