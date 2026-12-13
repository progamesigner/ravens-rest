package wake

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func TestRestartRestoresPendingWake(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wakeType string
		previous bool
		failed   bool
		acked    bool
		removed  bool
		empty    bool
	}{
		{name: "debounced", wakeType: "command"},
		{name: "successful previous wake", wakeType: "command", previous: true},
		{name: "failed previous wake", wakeType: "command", previous: true, failed: true},
		{name: "acked", wakeType: "command", acked: true},
		{name: "removed", wakeType: "command", removed: true},
		{name: "empty", wakeType: "command", empty: true},
		{name: "none", wakeType: "none"},
		{name: "events", wakeType: "mcp_events"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "ravens.db")
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			st, err := store.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			h, err := hub.New(ctx, st, log)
			if err != nil {
				t.Fatal(err)
			}
			w := New(h, log, Options{Debounce: time.Hour})
			t.Cleanup(w.Stop)
			resident, _, err := h.AddResident(hub.ResidentInput{Name: "Agent", Wake: &hub.Wake{Type: tc.wakeType, Argv: []string{"notify"}}})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.empty {
				if _, err := h.Dispatch(hub.DispatchInput{To: resident.ID, Title: "pending"}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.acked {
				if _, err := h.Ack(resident.ID, []int64{h.Inbox(resident.ID, 0, 1)[0].Seq}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.removed {
				if err := h.RemoveResident(resident.ID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.previous {
				h.RecordWake(resident.ID, tc.wakeType, !tc.failed, "previous attempt")
			}
			w.Stop()
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			st, err = store.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			h, err = hub.New(ctx, st, log)
			if err != nil {
				t.Fatal(err)
			}
			const gap = 250 * time.Millisecond
			var earliest time.Time
			if tc.previous {
				r, err := h.Resident(resident.ID)
				if err != nil || r.LastWake == nil {
					t.Fatalf("last wake not restored: %+v, %v", r, err)
				}
				earliest = r.LastWake.At.Add(gap)
			}
			calls := make(chan time.Time, 2)
			w = New(h, log, Options{
				Debounce: 5 * time.Millisecond, MinInterval: map[string]time.Duration{"command": gap},
				Run: func(context.Context, []string, string) (int, string) {
					calls <- time.Now()
					return 0, ""
				},
			})
			t.Cleanup(w.Stop)
			w.Idle()
			want := 1
			if tc.acked || tc.removed || tc.empty || tc.wakeType != "command" {
				want = 0
			}
			if len(calls) != want {
				t.Fatalf("got %d wakes after restart, want %d", len(calls), want)
			}
			if want == 1 && (<-calls).Before(earliest) {
				t.Fatal("wake did not respect persisted provider spacing")
			}
		})
	}
}

func newWaker(t *testing.T, opts ...Options) *Waker {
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
	var config Options
	if len(opts) > 0 {
		config = opts[0]
	}
	w := New(h, log, config)
	t.Cleanup(w.Stop)
	return w
}

func TestValidateWebhookURL(t *testing.T) {
	for _, raw := range []string{"http://[", "https://", "http:///path", "https://example.com/%zz", "https://example.com:bad"} {
		if _, err := hub.ValidateWake(&hub.Wake{Type: "webhook", URL: raw}); err == nil {
			t.Errorf("accepted malformed URL %q", raw)
		}
	}
}

func TestMalformedWebhookDelivery(t *testing.T) {
	w := newWaker(t)
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: "http://["}}, "wake", 0)
	if ok || retry || !strings.Contains(detail, "config") {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}

func TestWebhookRefusesPrivateAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("private server received wake")
	}))
	defer srv.Close()
	w := newWaker(t)
	for _, raw := range []string{srv.URL, strings.Replace(srv.URL, "http:", "https:", 1)} {
		ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: raw}}, "wake", 0)
		if ok || retry || !strings.Contains(detail, "config") {
			t.Errorf("%s: got %v, %q, %v", raw, ok, detail, retry)
		}
	}
}

func TestValidateWebhookSecret(t *testing.T) {
	for _, secret := range []string{"secret", "whsec_AAAA", "whsec_!!!"} {
		if _, err := hub.ValidateWake(&hub.Wake{Type: "webhook", URL: "https://example.com", Secret: secret}); err == nil {
			t.Errorf("accepted malformed secret %q", secret)
		}
	}
}

func TestWebhookSigningFailureDoesNotSend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("sent unsigned wake after signing failure")
	}))
	defer srv.Close()
	w := newWaker(t, Options{AllowInsecure: true})
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: srv.URL, Secret: "whsec_!!!"}}, "wake", 0)
	if ok || retry || !strings.Contains(detail, "config") {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}

func TestWebhookAllowsPrivateAddressOnlyWhenInsecure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	w := newWaker(t, Options{AllowInsecure: true})
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: srv.URL}}, "wake", 0)
	if !ok || retry || detail != "HTTP 204" {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}

func TestTextRejectsReplacedResident(t *testing.T) {
	w := newWaker(t, Options{Debounce: time.Hour})
	r, _, err := w.hub.AddResident(hub.ResidentInput{Name: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.hub.RemoveResident(r.ID); err != nil {
		t.Fatal(err)
	}
	replacement, _, err := w.hub.AddResident(hub.ResidentInput{Name: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.hub.MessageResident(replacement.ID, "REPLACEMENT_PRIVATE_MESSAGE", ""); err != nil {
		t.Fatal(err)
	}
	if text, count, err := Text(w.hub, r); !hub.IsCode(err, "not_found") || text != "" || count != 0 {
		t.Fatalf("stale resident read replacement inbox: %q, %d, %v", text, count, err)
	}
}

func TestWakeReplacementDuringDelivery(t *testing.T) {
	w := newWaker(t, Options{Debounce: time.Hour, Retries: 1, Backoff: func(int) time.Duration { return 0 }})
	r, _, err := w.hub.AddResident(hub.ResidentInput{Name: "old", Wake: &hub.Wake{Type: "command", Argv: []string{"old-destination"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.hub.MessageResident(r.ID, "original message", ""); err != nil {
		t.Fatal(err)
	}
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	calls := 0
	w.opts.Run = func(_ context.Context, argv []string, text string) (int, string) {
		calls++
		if calls > 1 {
			return 0, "unexpected retry"
		}
		if argv[0] != "old-destination" || !strings.Contains(text, "original message") {
			t.Errorf("wrong delivery: %v %s", argv, text)
		}
		close(entered)
		<-release
		return 1, "failed"
	}
	go func() {
		defer close(done)
		w.fire(r.ID)
	}()
	<-entered
	func() {
		defer close(release)
		if err := w.hub.RemoveResident(r.ID); err != nil {
			t.Fatal(err)
		}
		replacement, _, err := w.hub.AddResident(hub.ResidentInput{Name: "old"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.hub.MessageResident(replacement.ID, "REPLACEMENT_PRIVATE_MESSAGE", ""); err != nil {
			t.Fatal(err)
		}
	}()
	<-done
	replacement := w.hub.Residents()[0]
	if replacement.LastWake != nil || calls != 1 {
		t.Fatalf("stale wake affected replacement: LastWake=%+v calls=%d", replacement.LastWake, calls)
	}
}

func TestWebhookUsesSnapshotCount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct {
			Text    string `json:"text"`
			Unacked int    `json:"unacked"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Text != "snapshot text" || payload.Unacked != 3 {
			t.Errorf("wrong snapshot: %+v", payload)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	w := newWaker(t, Options{AllowInsecure: true})
	ok, detail, retry := w.deliver(hub.Resident{ID: "app", Wake: hub.Wake{Type: "webhook", URL: srv.URL}}, "snapshot text", 3)
	if !ok || retry {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}

func TestSameNameResidentDoesNotInheritTimerOrSpacing(t *testing.T) {
	calls := make(chan []string, 2)
	w := newWaker(t, Options{Debounce: 5 * time.Millisecond, Run: func(_ context.Context, argv []string, _ string) (int, string) {
		calls <- argv
		return 0, ""
	}})
	old, _, err := w.hub.AddResident(hub.ResidentInput{Name: "Same", Wake: &hub.Wake{Type: "command", Argv: []string{"old"}}})
	if err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.last[old.ID] = time.Now().Add(time.Hour)
	w.mu.Unlock()
	if _, err := w.hub.MessageResident(old.ID, "old", ""); err != nil {
		t.Fatal(err)
	}
	if err := w.hub.RemoveResident(old.ID); err != nil {
		t.Fatal(err)
	}
	next, _, err := w.hub.AddResident(hub.ResidentInput{Name: "Same", Wake: &hub.Wake{Type: "command", Argv: []string{"new"}}})
	if err != nil || next.ID == old.ID {
		t.Fatalf("replacement: %+v %v", next, err)
	}
	if _, err := w.hub.MessageResident(next.ID, "new", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case argv := <-calls:
		if len(argv) != 1 || argv[0] != "new" {
			t.Fatalf("old timer delivered: %v", argv)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("new resident blocked by old spacing or timer")
	}
	w.fire(old.ID)
	w.mu.Lock()
	oldTimer := w.timers[old.ID] != nil
	w.mu.Unlock()
	if !oldTimer {
		t.Fatal("test did not retain the old pending timer")
	}
	select {
	case argv := <-calls:
		t.Fatalf("old callback delivered to new resident: %v", argv)
	default:
	}
}
