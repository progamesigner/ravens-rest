package wake

import (
	"context"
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
			_, _, err = h.AddResident(hub.ResidentInput{ID: "agent", Name: "Agent", Wake: &hub.Wake{Type: tc.wakeType, Argv: []string{"notify"}}})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.empty {
				if _, err := h.Dispatch(hub.DispatchInput{To: "agent", Title: "pending"}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.acked {
				if _, err := h.Ack("agent", []int64{h.Inbox("agent", 0, 1)[0].Seq}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.removed {
				if err := h.RemoveResident("agent"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.previous {
				h.RecordWake("agent", tc.wakeType, !tc.failed, "previous attempt")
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
				r, err := h.Resident("agent")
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
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: "http://["}}, "wake")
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
		ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: raw}}, "wake")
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
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: srv.URL, Secret: "whsec_!!!"}}, "wake")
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
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: srv.URL}}, "wake")
	if !ok || retry || detail != "HTTP 204" {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}
