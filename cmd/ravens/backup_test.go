package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/server"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func TestBackupRestore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RAVENS_DATA", dir)
	ctx := context.Background()
	s, err := server.Start(ctx, server.Config{DataDir: dir, PublicAddr: "127.0.0.1:0", OwnerAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	resident, token, err := s.Hub.AddResident(hub.ResidentInput{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Hub.Dispatch(hub.DispatchInput{To: resident.ID, Title: "saved"}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"INSERT INTO event_subs VALUES ('sub', 'a', 'inbox.message', 'https://example.com', 'secret', 1)",
		"INSERT INTO verified_callbacks VALUES ('a', 'https://example.com', 1)",
		"INSERT INTO oauth_clients VALUES ('client', 'hash', 'client', '[]', 1)",
		"INSERT INTO oauth_grants VALUES ('grant', 'client', 'client', 'example.com', 'a', 'resource', 1, NULL)",
		"INSERT INTO oauth_tokens VALUES ('hash', 'grant', 'refresh', 1, NULL)",
	} {
		if _, err := s.DB().Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	want := s.Hub.Snapshot(now)
	backup := filepath.Join(t.TempDir(), "snapshot '? #.db")
	if err := run([]string{"backup", backup}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode: %v, %v", info, err)
	}
	before, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"backup", backup}); err == nil {
		t.Fatal("overwrote existing backup")
	}
	after, _ := os.ReadFile(backup)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("existing backup changed")
	}
	if err := run([]string{"restore", backup}); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("restore while running: %v", err)
	}
	if _, err := s.Hub.Dispatch(hub.DispatchInput{To: resident.ID, Title: "after snapshot"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"restore", backup}); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(dir, "ravens.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, err := hub.New(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, h.Snapshot(now)) {
		t.Fatal("restored state differs")
	}
	if _, ok := h.Authenticate(token); !ok {
		t.Fatal("resident token lost")
	}
	for table, check := range map[string]struct{ column, want string }{
		"event_subs": {"secret", "secret"}, "verified_callbacks": {"url", "https://example.com"},
		"oauth_clients": {"secret_hash", "hash"}, "oauth_grants": {"client_id", "client"},
		"oauth_tokens": {"hash", "hash"},
	} {
		var got string
		if err := st.DB().QueryRow("SELECT " + check.column + " FROM " + table).Scan(&got); err != nil || got != check.want {
			t.Fatalf("%s side table: %q, %v", table, got, err)
		}
	}
	info, err = os.Stat(filepath.Join(dir, "ravens.db"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("restored mode: %v, %v", info, err)
	}
}

func TestBackupRestoreRejectBadInputs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RAVENS_DATA", dir)
	for _, args := range [][]string{{"backup"}, {"restore"}, {"backup", "a", "b"}, {"restore", "a", "b"}} {
		if err := run(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	dest := filepath.Join(t.TempDir(), "backup.db")
	if err := run([]string{"backup", dest}); err == nil {
		t.Fatal("backed up nonexistent database")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("failed backup left output: %v", err)
	}
	path := filepath.Join(dir, "ravens.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	before, _ := os.ReadFile(path)
	bad := filepath.Join(t.TempDir(), "bad.db")
	if err := os.WriteFile(bad, []byte("not SQLite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"restore", bad}); err == nil {
		t.Fatal("restored invalid database")
	}
	after, _ := os.ReadFile(path)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("failed restore changed database")
	}
	if err := run([]string{"restore", path}); err == nil {
		t.Fatal("accepted database as its own restore source")
	}
}

func TestRestoreIntoFreshOrDamagedDataDir(t *testing.T) {
	ctx := context.Background()
	source := filepath.Join(t.TempDir(), "snapshot.db")
	st, err := store.Open(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, "notice.posted", "a", hub.Data{ID: "N-1", Title: "saved"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, damaged := range []bool{false, true} {
		dir := t.TempDir()
		t.Setenv("RAVENS_DATA", dir)
		if damaged {
			if err := os.WriteFile(filepath.Join(dir, "ravens.db"), []byte("damaged"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := run([]string{"restore", source}); err != nil {
			t.Fatalf("restore (damaged=%v): %v", damaged, err)
		}
		restored, err := store.Open(ctx, filepath.Join(dir, "ravens.db"))
		if err != nil {
			t.Fatal(err)
		}
		events, err := restored.Since(ctx, 0)
		_ = restored.Close()
		if err != nil || len(events) != 1 || events[0].Type != "notice.posted" {
			t.Fatalf("restored events: %+v, %v", events, err)
		}
	}
}

func TestRestoreCheckpointsCrashWAL(t *testing.T) {
	ctx := context.Background()
	if os.Getenv("RAVENS_TEST_CRASH_WAL") == "1" {
		st, err := store.Open(ctx, filepath.Join(dataDir(), "ravens.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Append(ctx, "notice.posted", "a", hub.Data{ID: "N-9", Title: "stale"}); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	t.Setenv("RAVENS_DATA", dir)
	cmd := exec.Command(os.Args[0], "-test.run=^TestRestoreCheckpointsCrashWAL$")
	cmd.Env = append(os.Environ(), "RAVENS_TEST_CRASH_WAL=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create crash WAL: %v: %s", err, out)
	}
	info, err := os.Stat(filepath.Join(dir, "ravens.db-wal"))
	if err != nil || info.Size() == 0 {
		t.Fatalf("crash left no WAL: %v, %v", info, err)
	}
	source := filepath.Join(t.TempDir(), "backup.db")
	st, err := store.Open(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(ctx, "notice.posted", "a", hub.Data{ID: "N-1", Title: "saved"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"restore", source}); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, filepath.Join(dir, "ravens.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	events, err := restored.Since(ctx, 0)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0].Data), "saved") {
		t.Fatalf("stale WAL replayed after restore: %+v, %v", events, err)
	}
}
