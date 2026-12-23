-- Local accounts and sessions (T09.2). Columns added to users are
-- nullable for SQLite's ALTER TABLE; the server always writes them.
ALTER TABLE users ADD COLUMN display_name TEXT;
ALTER TABLE users ADD COLUMN updated_at TEXT;
ALTER TABLE users ADD COLUMN password_changed_at TEXT;
ALTER TABLE users ADD COLUMN disabled_at TEXT;
ALTER TABLE users ADD COLUMN last_sign_in_at TEXT;
UPDATE users SET updated_at = created_at, password_changed_at = created_at;

-- setup_state keeps who enrolled first, but no longer as a foreign key:
-- that administrator may be deleted once another one exists.
CREATE TABLE setup_state_new (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  completed_at TEXT,
  admin_user_id TEXT,
  CHECK ((completed_at IS NULL) = (admin_user_id IS NULL))
);
INSERT INTO setup_state_new (id, completed_at, admin_user_id)
  SELECT id, completed_at, admin_user_id FROM setup_state;
DROP TABLE setup_state;
ALTER TABLE setup_state_new RENAME TO setup_state;

-- One row per sign-in. id is public (it names the session in the API);
-- id_hash is the hex SHA-256 of the secret in the cookie, which is never
-- stored.
CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  id_hash TEXT NOT NULL UNIQUE CHECK (length(id_hash) = 64),
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('web', 'device')),
  device_label TEXT,
  created_at TEXT NOT NULL,
  last_seen_at TEXT NOT NULL,
  idle_expires_at TEXT NOT NULL,
  absolute_expires_at TEXT NOT NULL,
  ip_prefix TEXT,
  user_agent TEXT,
  revoked_at TEXT
);

CREATE INDEX idx_sessions_user_id ON sessions (user_id);
