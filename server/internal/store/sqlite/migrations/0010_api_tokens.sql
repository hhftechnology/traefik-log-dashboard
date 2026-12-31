-- API tokens (T09.5). id is public and part of the token text; secret_hash
-- is the hex SHA-256 of its secret, which is never stored. scopes and
-- agent_ids are JSON arrays; agent_ids is NULL when the token may use every
-- agent its owner may.
CREATE TABLE api_tokens (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  secret_hash TEXT NOT NULL CHECK (length(secret_hash) = 64),
  scopes TEXT NOT NULL,
  agent_ids TEXT,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  last_used_at TEXT,
  revoked_at TEXT
);

CREATE INDEX idx_api_tokens_user_id ON api_tokens (user_id);
