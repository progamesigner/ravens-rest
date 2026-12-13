package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestBackupSnapshotsCommittedTransaction(t *testing.T) {
	ctx := context.Background()
	source := filepath.Join(t.TempDir(), "ravens.db")
	st, err := Open(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		"INSERT INTO events (at_ms, type, actor, data) VALUES (1, 'notice.posted', 'a', '{}')",
		"INSERT INTO event_subs VALUES ('sub', 'a', 'inbox.message', 'https://example.com', 'secret', 1)",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, want int) {
		t.Helper()
		dest := filepath.Join(t.TempDir(), name+".db")
		if err := Backup(ctx, source, dest); err != nil {
			t.Fatal(err)
		}
		snapshot, err := Open(ctx, dest)
		if err != nil {
			t.Fatal(err)
		}
		defer snapshot.Close()
		for _, table := range []string{"events", "event_subs"} {
			var count int
			if err := snapshot.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != want {
				t.Fatalf("%s has %d rows, want %d: %v", table, count, want, err)
			}
		}
		var integrity string
		if err := snapshot.DB().QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
			t.Fatalf("snapshot integrity: %q, %v", integrity, err)
		}
	}
	check("uncommitted", 0)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	check("committed", 1)
}

func TestDataDirLock(t *testing.T) {
	dir := t.TempDir()
	first, err := LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := LockDataDir(dir); err == nil {
		_ = second.Close()
		t.Fatal("acquired an already held lock")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := LockDataDir(dir)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	_ = second.Close()
}
