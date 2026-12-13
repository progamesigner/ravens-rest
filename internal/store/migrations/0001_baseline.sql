-- The event log: every change to hub state is one row, and the state is folded from it.
CREATE TABLE events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	at_ms INTEGER NOT NULL,
	type TEXT NOT NULL,
	actor TEXT NOT NULL,
	data TEXT NOT NULL
);

-- MCP Events webhook subscriptions. Secrets live here, not in the log.
CREATE TABLE event_subs (
	id TEXT PRIMARY KEY,
	resident TEXT NOT NULL,
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	secret TEXT NOT NULL,
	expires_ms INTEGER NOT NULL
);
CREATE INDEX event_subs_resident ON event_subs (resident);

-- Callback URLs that answered the verification challenge, per resident.
CREATE TABLE verified_callbacks (
	resident TEXT NOT NULL,
	url TEXT NOT NULL,
	at_ms INTEGER NOT NULL,
	PRIMARY KEY (resident, url)
);

-- OAuth clients from dynamic registration. Client ID Metadata Document clients are not stored.
CREATE TABLE oauth_clients (
	id TEXT PRIMARY KEY,
	secret_hash TEXT NOT NULL,
	name TEXT NOT NULL,
	redirect_uris TEXT NOT NULL,
	created_ms INTEGER NOT NULL
);

-- One grant per approved connection: a client acting as a resident.
CREATE TABLE oauth_grants (
	id TEXT PRIMARY KEY,
	client_id TEXT NOT NULL,
	client_name TEXT NOT NULL,
	redirect_host TEXT NOT NULL,
	resident TEXT NOT NULL,
	resource TEXT NOT NULL,
	created_ms INTEGER NOT NULL,
	revoked_ms INTEGER
);

-- Access and refresh tokens, stored as SHA-256 hashes.
CREATE TABLE oauth_tokens (
	hash TEXT PRIMARY KEY,
	grant_id TEXT NOT NULL REFERENCES oauth_grants (id),
	kind TEXT NOT NULL,
	expires_ms INTEGER NOT NULL,
	used_ms INTEGER
);
CREATE INDEX oauth_tokens_grant ON oauth_tokens (grant_id);
