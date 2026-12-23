-- OpenID Connect sign-in (T09.4). An account at a provider is bound by
-- issuer and subject, never by email.
CREATE TABLE user_identities (
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  last_sign_in_at TEXT,
  PRIMARY KEY (issuer, subject)
);

CREATE INDEX idx_user_identities_user_id ON user_identities (user_id);

-- Sign-ins sent to the provider, kept for ten minutes and taken once. The
-- state and the browser binding are stored as SHA-256 only.
CREATE TABLE oidc_pending (
  state_hash TEXT PRIMARY KEY CHECK (length(state_hash) = 64),
  binding_hash TEXT NOT NULL CHECK (length(binding_hash) = 64),
  nonce TEXT NOT NULL,
  pkce_verifier TEXT NOT NULL,
  return_to TEXT,
  client_kind TEXT NOT NULL CHECK (client_kind IN ('web', 'mobile')),
  app_challenge TEXT,
  app_redirect TEXT,
  app_state TEXT,
  link_user_id TEXT,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL
);

-- Single-use codes handed to the mobile app, kept for 60 seconds as
-- SHA-256 and bound to the app's PKCE challenge.
CREATE TABLE oidc_app_codes (
  code_hash TEXT PRIMARY KEY CHECK (length(code_hash) = 64),
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  app_challenge TEXT NOT NULL,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL
);
