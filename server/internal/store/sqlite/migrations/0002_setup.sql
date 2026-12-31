CREATE TABLE users (
  id TEXT PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('viewer', 'operator', 'admin')),
  disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
  created_at TEXT NOT NULL
);

-- One row only. completed_at stays NULL until the first administrator
-- exists; setup sets it in the same transaction that creates the user.
CREATE TABLE setup_state (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  completed_at TEXT,
  admin_user_id TEXT REFERENCES users (id),
  CHECK ((completed_at IS NULL) = (admin_user_id IS NULL))
);

INSERT INTO setup_state (id, completed_at, admin_user_id) VALUES (1, NULL, NULL);
