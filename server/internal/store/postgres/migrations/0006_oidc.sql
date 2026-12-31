-- Mirrors sqlite/migrations/0006_oidc.sql.
CREATE TABLE user_identities (
  issuer TEXT COLLATE "C" NOT NULL,
  subject TEXT COLLATE "C" NOT NULL,
  user_id TEXT COLLATE "C" NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL,
  last_sign_in_at TIMESTAMPTZ,
  PRIMARY KEY (issuer, subject)
);

CREATE INDEX idx_user_identities_user_id ON user_identities (user_id);

CREATE TABLE oidc_pending (
  state_hash TEXT COLLATE "C" PRIMARY KEY CHECK (length(state_hash) = 64),
  binding_hash TEXT COLLATE "C" NOT NULL CHECK (length(binding_hash) = 64),
  nonce TEXT NOT NULL,
  pkce_verifier TEXT NOT NULL,
  return_to TEXT,
  client_kind TEXT NOT NULL CHECK (client_kind IN ('web', 'mobile')),
  app_challenge TEXT,
  app_redirect TEXT,
  app_state TEXT,
  link_user_id TEXT COLLATE "C",
  created_at TIMESTAMPTZ NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE oidc_app_codes (
  code_hash TEXT COLLATE "C" PRIMARY KEY CHECK (length(code_hash) = 64),
  user_id TEXT COLLATE "C" NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  app_challenge TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL
);
