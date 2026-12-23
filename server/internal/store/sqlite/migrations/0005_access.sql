-- Per-user agent access and permission grants (T09.6). agent_id '*' means
-- every agent, including agents added later; it can't be an agent's ID.
-- Agents are not a foreign key: an agent from the environment may be
-- granted before the registry lists it. Deleting an agent deletes its rows.
CREATE TABLE agent_grants (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL,
  granted_by TEXT,
  granted_at TEXT NOT NULL,
  PRIMARY KEY (user_id, agent_id)
);

CREATE INDEX idx_agent_grants_agent_id ON agent_grants (agent_id);

CREATE TABLE permission_grants (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  permission TEXT NOT NULL,
  granted_by TEXT,
  granted_at TEXT NOT NULL,
  PRIMARY KEY (user_id, permission)
);
