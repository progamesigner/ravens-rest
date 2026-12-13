package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/store"
)

func TestMigrationsPreserveBaselineState(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "baseline.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	baseline, err := os.ReadFile("../store/migrations/0001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(baseline)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at_ms INTEGER NOT NULL); INSERT INTO schema_migrations VALUES (1, 1)"); err != nil {
		t.Fatal(err)
	}
	expires := time.UnixMilli(2000000000000).UTC()
	fixture := []struct {
		typ, actor string
		data       Data
	}{
		{"resident.added", Owner, Data{ID: "a", Name: "Alice", TokenHash: hash("rr_fixture"), Wake: &Wake{Type: "none"}}},
		{"task.created", Owner, Data{ID: "T-4", To: "a", Title: "Inspect backup", Body: "Keep history"}},
		{"task.status", "a", Data{ID: "T-4", Status: "waiting"}},
		{"question.asked", "a", Data{ID: "Q-2", Text: "Restore?", TaskID: "T-4", Idem: "question"}},
		{"question.answered", Owner, Data{ID: "Q-2", Answer: "yes"}},
		{"approval.requested", "a", Data{ID: "A-3", Action: "Restore", ExpiresAt: &expires}},
		{"approval.decided", Owner, Data{ID: "A-3", Decision: "approve"}},
		{"notice.posted", "a", Data{ID: "N-5", Title: "Ready", Idem: "notice"}},
		{"notice.dismissed", Owner, Data{ID: "N-5"}},
		{"message.sent", Owner, Data{ID: "M-6", To: "a", Text: "Proceed", TaskID: "T-4"}},
		{"inbox.acked", "a", Data{Seqs: []int64{2, 5}}},
		{"wake.attempted", Owner, Data{Resident: "a", OK: true, Detail: "delivered"}},
	}
	want := newState()
	for i, f := range fixture {
		raw, err := json.Marshal(f.data)
		if err != nil {
			t.Fatal(err)
		}
		at := time.UnixMilli(1700000000000 + int64(i)).UTC()
		seq := int64(i + 1)
		if _, err := db.Exec("INSERT INTO events (seq, at_ms, type, actor, data) VALUES (?, ?, ?, ?, ?)", seq, at.UnixMilli(), f.typ, f.actor, string(raw)); err != nil {
			t.Fatal(err)
		}
		want.apply(Ev{Seq: seq, At: at, Type: f.typ, Actor: f.actor, D: f.data})
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, err := New(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, h.state) {
		t.Fatal("migrations changed folded baseline state")
	}
	files, err := filepath.Glob("../store/migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := st.DB().QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&version); err != nil || version != len(files) {
		t.Fatalf("migration version = %d, files = %d: %v", version, len(files), err)
	}
	if _, ok := h.Authenticate("rr_fixture"); !ok {
		t.Fatal("migration lost resident authentication")
	}
	task, err := h.Dispatch(DispatchInput{To: "a", Title: "Next"})
	if err != nil || task.ID != "T-5" {
		t.Fatalf("migration lost ID counters: %+v, %v", task, err)
	}
}
