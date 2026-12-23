-- Authenticator codes and recovery codes (T09.3). Secrets are stored only
-- encrypted, under a key kept outside the database; key_id names that key
-- so it can rotate. A pending enrollment waits beside the confirmed one
-- until one valid code confirms it.
CREATE TABLE user_totp (
  user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  secret_ciphertext TEXT,
  key_id TEXT,
  confirmed_at TEXT,
  last_step INTEGER NOT NULL DEFAULT 0,
  pending_ciphertext TEXT,
  pending_key_id TEXT,
  pending_created_at TEXT,
  recovery_code_used_at TEXT,
  CHECK ((secret_ciphertext IS NULL) = (key_id IS NULL)),
  CHECK ((secret_ciphertext IS NULL) = (confirmed_at IS NULL)),
  CHECK ((pending_ciphertext IS NULL) = (pending_key_id IS NULL)),
  CHECK ((pending_ciphertext IS NULL) = (pending_created_at IS NULL))
);

-- code_hash is the hex SHA-256 of the normalized code; the code itself is
-- never stored.
CREATE TABLE recovery_codes (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  code_hash TEXT NOT NULL CHECK (length(code_hash) = 64),
  created_at TEXT NOT NULL,
  used_at TEXT,
  PRIMARY KEY (user_id, code_hash)
);
