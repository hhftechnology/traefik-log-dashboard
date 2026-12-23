-- Mirrors sqlite/migrations/0005_second_factor.sql.
CREATE TABLE user_totp (
  user_id TEXT COLLATE "C" PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  secret_ciphertext TEXT,
  key_id TEXT,
  confirmed_at TIMESTAMPTZ,
  last_step BIGINT NOT NULL DEFAULT 0,
  pending_ciphertext TEXT,
  pending_key_id TEXT,
  pending_created_at TIMESTAMPTZ,
  recovery_code_used_at TIMESTAMPTZ,
  CHECK ((secret_ciphertext IS NULL) = (key_id IS NULL)),
  CHECK ((secret_ciphertext IS NULL) = (confirmed_at IS NULL)),
  CHECK ((pending_ciphertext IS NULL) = (pending_key_id IS NULL)),
  CHECK ((pending_ciphertext IS NULL) = (pending_created_at IS NULL))
);

CREATE TABLE recovery_codes (
  user_id TEXT COLLATE "C" NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  code_hash TEXT COLLATE "C" NOT NULL CHECK (length(code_hash) = 64),
  created_at TIMESTAMPTZ NOT NULL,
  used_at TIMESTAMPTZ,
  PRIMARY KEY (user_id, code_hash)
);
