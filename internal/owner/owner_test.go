package owner

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/events"
	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func TestPublicOldSnapshotDoesNotUseSameNameReplacement(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ravens.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h, err := hub.New(context.Background(), st, log)
	if err != nil {
		t.Fatal(err)
	}
	api := &API{Hub: h, Events: events.New(h, st.DB(), log, events.Options{})}
	old, _, err := h.AddResident(hub.ResidentInput{Name: "Same"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveResident(old.ID); err != nil {
		t.Fatal(err)
	}
	next, _, err := h.AddResident(hub.ResidentInput{Name: "Same"})
	if err != nil || next.ID == old.ID {
		t.Fatalf("replacement: %+v %v", next, err)
	}
	if _, err := h.MessageResident(next.ID, "new private message", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec("INSERT INTO event_subs VALUES (?, ?, ?, ?, ?, ?)", "new-sub", next.ID, events.EventName, "https://example.com", "secret", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	stale := api.public(old)
	current := api.public(next)
	if stale.ID != old.ID || stale.Name != old.Name || stale.Unacked != 0 || stale.Subscribed {
		t.Fatalf("old public snapshot includes replacement state: %+v", stale)
	}
	if current.Unacked != 1 || !current.Subscribed {
		t.Fatalf("missing current state: %+v", current)
	}
}
