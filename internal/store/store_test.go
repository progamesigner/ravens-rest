package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestUpgradeBaselinePreservesOAuthData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ravens.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	baseline, err := migrationFiles.ReadFile("migrations/0001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(baseline)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
  CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at_ms INTEGER NOT NULL);
  INSERT INTO schema_migrations VALUES (1, 0);
  INSERT INTO oauth_grants VALUES ('grant', 'client', 'app', 'app.example', 'app', 'https://hub.example/mcp', 0, NULL);
  INSERT INTO oauth_tokens VALUES ('token-hash', 'grant', 'access', 1000, NULL);
 `); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := st.DB().QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatal("schema did not advance", version)
	}
	var grant string
	if err := st.DB().QueryRow(`SELECT grant_id FROM oauth_tokens WHERE hash = 'token-hash'`).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	if grant != "grant" {
		t.Fatal("existing OAuth token changed", grant)
	}
	if _, err := st.DB().Exec(`INSERT INTO oauth_spent_codes VALUES ('code-hash', 'grant', 1000)`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.DB().QueryRow(`SELECT grant_id FROM oauth_spent_codes WHERE hash = 'code-hash'`).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	if grant != "grant" {
		t.Fatal("spent code did not survive reopening", grant)
	}
}
