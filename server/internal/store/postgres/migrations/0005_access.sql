-- Mirrors sqlite/migrations/0005_access.sql.
CREATE TABLE agent_grants (
  user_id TEXT COLLATE "C" NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  agent_id TEXT COLLATE "C" NOT NULL,
  granted_by TEXT,
  granted_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (user_id, agent_id)
);

CREATE INDEX idx_agent_grants_agent_id ON agent_grants (agent_id);

CREATE TABLE permission_grants (
  user_id TEXT COLLATE "C" NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  permission TEXT COLLATE "C" NOT NULL,
  granted_by TEXT,
  granted_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (user_id, permission)
);
