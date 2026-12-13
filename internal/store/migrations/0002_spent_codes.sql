-- Keep authorization code replay evidence across daemon restarts.
CREATE TABLE oauth_spent_codes (
	hash TEXT PRIMARY KEY,
	grant_id TEXT NOT NULL REFERENCES oauth_grants (id),
	expires_ms INTEGER NOT NULL
);
CREATE INDEX oauth_spent_codes_expiry ON oauth_spent_codes (expires_ms);
