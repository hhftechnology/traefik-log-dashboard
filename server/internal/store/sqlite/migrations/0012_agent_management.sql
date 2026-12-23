-- Agent management through the v1 API (T11.2): an agent can be disabled,
-- registrations keep when they were made and last changed, and a user's
-- selection holds several agents in order. Rows already stored are enabled
-- and dated at the migration.

ALTER TABLE agents ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1));
ALTER TABLE agents ADD COLUMN created_at TEXT NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN updated_at TEXT NOT NULL DEFAULT '';
UPDATE agents SET created_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now'),
  updated_at = strftime('%Y-%m-%dT%H:%M:%f000Z', 'now');

-- agent_selections (one agent per user) is replaced by agent_selection_sets,
-- one row per user who set a selection, even an empty one, and
-- agent_selection_items, its agents in order. Removing an agent removes it
-- from every selection and leaves the rest.

CREATE TABLE agent_selection_sets (
  user_id TEXT PRIMARY KEY,
  updated_at TEXT NOT NULL
);

CREATE TABLE agent_selection_items (
  user_id TEXT NOT NULL REFERENCES agent_selection_sets (user_id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  PRIMARY KEY (user_id, agent_id)
);

CREATE INDEX idx_agent_selection_items_agent_id ON agent_selection_items (agent_id);

INSERT INTO agent_selection_sets (user_id, updated_at) SELECT user_id, updated_at FROM agent_selections;
INSERT INTO agent_selection_items (user_id, agent_id, position) SELECT user_id, agent_id, 0 FROM agent_selections;
DROP TABLE agent_selections;
