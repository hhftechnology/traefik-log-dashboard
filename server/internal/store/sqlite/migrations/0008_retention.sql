-- How far retention got with each pruned table: the agent a stopped cycle
-- resumes from ('' when none is in progress), every row pruned so far and
-- when the last whole cycle ended. A batch's deletes and its update here
-- commit together, so a resumed cycle never counts a row twice.

CREATE TABLE summary_prune (
  target TEXT PRIMARY KEY CHECK (target IN ('minute', 'hour', 'day', 'coverage')),
  agent_id TEXT NOT NULL,
  deleted INTEGER NOT NULL CHECK (deleted >= 0),
  finished_ms INTEGER,
  updated_at TEXT NOT NULL
) WITHOUT ROWID;
