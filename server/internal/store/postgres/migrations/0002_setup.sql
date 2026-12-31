-- Mirrors sqlite/migrations/0002_setup.sql.

CREATE TABLE users (
  id TEXT COLLATE "C" PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('viewer', 'operator', 'admin')),
  disabled BOOLEAN NOT NULL DEFAULT FALSE,
  created_at TIMESTAMPTZ NOT NULL
);

-- One row only. completed_at stays NULL until the first administrator
-- exists; setup sets it in the same transaction that creates the user.
CREATE TABLE setup_state (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  completed_at TIMESTAMPTZ,
  admin_user_id TEXT COLLATE "C" REFERENCES users (id),
  CHECK ((completed_at IS NULL) = (admin_user_id IS NULL))
);

INSERT INTO setup_state (id, completed_at, admin_user_id) VALUES (1, NULL, NULL);
