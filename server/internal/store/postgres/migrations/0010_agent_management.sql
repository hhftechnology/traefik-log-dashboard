-- Mirrors sqlite/migrations/0010_agent_management.sql.

ALTER TABLE agents ADD COLUMN enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE agents ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT date_trunc('microseconds', now());
ALTER TABLE agents ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT date_trunc('microseconds', now());
ALTER TABLE agents ALTER COLUMN created_at DROP DEFAULT;
ALTER TABLE agents ALTER COLUMN updated_at DROP DEFAULT;


CREATE TABLE agent_selection_sets (
  user_id TEXT COLLATE "C" PRIMARY KEY,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE agent_selection_items (
  user_id TEXT COLLATE "C" NOT NULL REFERENCES agent_selection_sets (user_id) ON DELETE CASCADE,
  agent_id TEXT COLLATE "C" NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  PRIMARY KEY (user_id, agent_id)
);

CREATE INDEX idx_agent_selection_items_agent_id ON agent_selection_items (agent_id);

INSERT INTO agent_selection_sets (user_id, updated_at) SELECT user_id, updated_at FROM agent_selections;
INSERT INTO agent_selection_items (user_id, agent_id, position) SELECT user_id, agent_id, 0 FROM agent_selections;
DROP TABLE agent_selections;
