package events

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func newEvents(t *testing.T) *Events {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ravens.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h, err := hub.New(context.Background(), st, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AddResident(hub.ResidentInput{ID: "dots", Name: "Dots"}); err != nil {
		t.Fatal(err)
	}
	return New(h, st.DB(), log, Options{AllowInsecure: true})
}

func TestSubscribeRefusesRemovedResidentAfterVerification(t *testing.T) {
	for _, recreate := range []bool{false, true} {
		t.Run(map[bool]string{false: "removed", true: "recreated"}[recreate], func(t *testing.T) {
			ev := newEvents(t)
			started, release := make(chan struct{}), make(chan struct{})
			rx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				close(started)
				<-release
				_ = json.NewEncoder(w).Encode(map[string]any{"challenge": body["challenge"]})
			}))
			defer rx.Close()
			resp, err := rx.Client().Get(rx.URL)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("GET callback status = %d, want %d", resp.StatusCode, http.StatusMethodNotAllowed)
			}
			p := Params{Name: EventName}
			p.Delivery.Mode, p.Delivery.URL = "webhook", rx.URL
			p.Delivery.Secret = "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 32))
			done := make(chan error, 1)
			go func() { _, err := ev.Subscribe(context.Background(), "dots", p); done <- err }()
			<-started
			removeErr := ev.hub.RemoveResident("dots")
			var addErr error
			if recreate {
				_, _, addErr = ev.hub.AddResident(hub.ResidentInput{ID: "dots", Name: "Replacement"})
			}
			close(release)
			err = <-done
			if removeErr != nil || addErr != nil {
				t.Fatalf("remove: %v; recreate: %v", removeErr, addErr)
			}
			if err == nil {
				t.Error("verification succeeded after the resident was removed")
			}
			for _, table := range []string{"event_subs", "verified_callbacks"} {
				var n int
				if err := ev.db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE resident = ?", "dots").Scan(&n); err != nil {
					t.Fatal(err)
				}
				if n != 0 {
					t.Errorf("%s retained %d rows for the removed resident", table, n)
				}
			}
		})
	}
}

func TestSubscribeKeepsLiveResidentAfterVerification(t *testing.T) {
	ev := newEvents(t)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	rx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"challenge": body["challenge"]})
	}))
	defer rx.Close()
	resp, err := rx.Client().Get(rx.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET callback status = %d, want %d", resp.StatusCode, http.StatusMethodNotAllowed)
	}
	p := Params{Name: EventName}
	p.Delivery.Mode, p.Delivery.URL = "webhook", rx.URL
	p.Delivery.Secret = "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 32))
	done := make(chan error, 1)
	go func() { _, err := ev.Subscribe(context.Background(), "dots", p); done <- err }()
	<-started
	name := "Updated"
	_, updateErr := ev.hub.UpdateResident("dots", hub.ResidentPatch{Name: &name})
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if updateErr != nil {
		t.Fatal(updateErr)
	}
	if _, err := ev.Subscribe(context.Background(), "dots", p); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || !ev.Subscribed("dots") {
		t.Fatal("renewal did not reuse the live resident's verified callback")
	}
	if err := ev.hub.RemoveResident("dots"); err != nil {
		t.Fatal(err)
	}
	if ev.Subscribed("dots") {
		t.Fatal("removed resident retained its subscription")
	}
	if _, _, err := ev.hub.AddResident(hub.ResidentInput{ID: "dots", Name: "Replacement"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ev.Subscribe(context.Background(), "dots", p); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || !ev.Subscribed("dots") {
		t.Fatal("replacement resident did not verify its callback")
	}
}

func TestPollDoesNotSkipConcurrentMessages(t *testing.T) {
	ev := newEvents(t)
	const messages = 2000
	done := make(chan error, 1)
	go func() {
		for range messages {
			if _, err := ev.hub.MessageResident("dots", "message", ""); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	cursor := "0"
	seen := make(map[string]bool)
	finished := false
	for !finished || cursor != strconv.FormatInt(ev.hub.Seq(), 10) {
		page, err := ev.Poll("dots", Params{Name: EventName, Cursor: &cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range page["events"].([]map[string]any) {
			id := event["eventId"].(string)
			if seen[id] {
				t.Fatalf("duplicate event %s", id)
			}
			seen[id] = true
		}
		cursor = page["cursor"].(string)
		if !finished {
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
				finished = true
			default:
			}
		}
	}
	if len(seen) != messages {
		t.Fatalf("poll returned %d of %d messages, cursor %s", len(seen), messages, cursor)
	}
}
