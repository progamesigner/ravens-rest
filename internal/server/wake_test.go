package server_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/server"
	"github.com/progamesigner/ravens-rest/internal/store"
	"github.com/progamesigner/ravens-rest/internal/wake"
	"github.com/progamesigner/ravens-rest/internal/webhooks"
)

func withWake(f func(c *server.Config)) opt { return f }

func gaps(d time.Duration) map[string]time.Duration {
	return map[string]time.Duration{"webhook": d, "claude_routine": d, "hc": d, "command": d}
}

func TestFailedStartDoesNotWakePendingResidents(t *testing.T) {
	for _, listener := range []string{"public", "owner"} {
		t.Run(listener, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			st, err := store.Open(ctx, filepath.Join(dir, "ravens.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			h, err := hub.New(ctx, st, log)
			if err != nil {
				t.Fatal(err)
			}
			resident, _, err := h.AddResident(hub.ResidentInput{Name: "Agent", Wake: &hub.Wake{Type: "command", Argv: []string{"notify"}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.MessageResident(resident.ID, "pending", ""); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			occupied, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer occupied.Close()
			calls := make(chan struct{}, 2)
			cfg := server.Config{
				DataDir: dir, OwnerToken: "test", Log: log,
				PublicAddr: "127.0.0.1:0", OwnerAddr: "127.0.0.1:0",
				Wake: wake.Options{Debounce: 30 * time.Millisecond, Run: func(context.Context, []string, string) (int, string) {
					calls <- struct{}{}
					return 0, ""
				}},
			}
			if listener == "public" {
				cfg.PublicAddr = occupied.Addr().String()
			} else {
				cfg.OwnerAddr = occupied.Addr().String()
			}
			if s, err := server.Start(ctx, cfg); err == nil {
				_ = s.Close()
				t.Fatal("expected occupied listener to prevent startup")
			}
			select {
			case <-calls:
				t.Fatal("command wake ran after failed startup")
			case <-time.After(150 * time.Millisecond):
			}
			cfg.PublicAddr, cfg.OwnerAddr = "127.0.0.1:0", "127.0.0.1:0"
			s, err := server.Start(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			s.Waker.Idle()
			if len(calls) != 1 {
				t.Fatalf("got %d wakes after successful startup, want 1", len(calls))
			}
		})
	}
}

func TestWebhookWakeBatchesABurstWithBearer(t *testing.T) {
	rx := newReceiver(t, nil)
	h := start(t, withWake(func(c *server.Config) {
		c.Wake.Debounce = 80 * time.Millisecond
		c.Wake.MinInterval = gaps(0)
		c.Wake.HTTP = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	}))
	addResident(t, h, "grok", &hub.Wake{Type: "webhook", URL: rx.URL + "/fire", Bearer: "gk_secret"})
	id := h.residentID("grok")
	// Keep the burst inside the debounce window even when SQLite commits are slow.
	synctest.Test(t, func(t *testing.T) {
		for _, title := range []string{"one", "two", "three"} {
			if _, err := h.Hub.Dispatch(hub.DispatchInput{To: id, Title: title}); err != nil {
				t.Fatal(err)
			}
		}
		h.Waker.Idle()
	})
	g := rx.all()
	if len(g) != 1 {
		t.Fatal("a burst must wake once", len(g))
	}
	text := g[0].JSON["text"].(string)
	if g[0].Header.Get("Authorization") != "Bearer gk_secret" || !strings.Contains(text, "3 new item") || !strings.Contains(text, "three") {
		t.Fatal(g[0].Header, text)
	}
	until(t, func() bool { r, _ := h.Hub.Resident(h.residentID("grok")); return r.LastWake != nil && r.LastWake.OK })
}

func TestWebhookWakeSignsWithASecret(t *testing.T) {
	rx := newReceiver(t, nil)
	h := start(t, withWake(func(c *server.Config) { c.Wake.MinInterval = gaps(0) }))
	sec := secret(t)
	addResident(t, h, "grok", &hub.Wake{Type: "webhook", URL: rx.URL, Secret: sec})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "x"})
	until(t, func() bool { return rx.count() == 1 })
	if g := rx.all()[0]; !webhooks.Verify(sec, g.Header, g.Body, time.Now(), time.Minute) {
		t.Fatal("wake must verify")
	}
}

func TestSecondBurstWaitsForTheInterval(t *testing.T) {
	rx := newReceiver(t, nil)
	h := start(t, withWake(func(c *server.Config) {
		c.Wake.Debounce = 20 * time.Millisecond
		c.Wake.MinInterval = gaps(400 * time.Millisecond)
	}))
	addResident(t, h, "grok", &hub.Wake{Type: "webhook", URL: rx.URL})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "a"})
	until(t, func() bool { return rx.count() == 1 })
	first := time.Now()
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "b"})
	until(t, func() bool { return rx.count() == 2 })
	if time.Since(first) < 300*time.Millisecond {
		t.Fatal("did not wait for the interval")
	}
}

func TestNoWakeWhenAckedAndRetriesOnlyServerErrors(t *testing.T) {
	var mu sync.Mutex
	mode := 503
	rx := newReceiver(t, func(got) (int, any) { mu.Lock(); defer mu.Unlock(); return mode, map[string]any{} })
	h := start(t, withWake(func(c *server.Config) {
		c.Wake.Debounce = 60 * time.Millisecond
		c.Wake.MinInterval = gaps(0)
		c.Wake.Retries = 2
	}))
	addResident(t, h, "grok", &hub.Wake{Type: "webhook", URL: rx.URL})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "a"})
	var seqs []int64
	for _, it := range h.Hub.Inbox(h.residentID("grok"), 0, 100) {
		seqs = append(seqs, it.Seq)
	}
	_, _ = h.Hub.Ack(h.residentID("grok"), seqs)
	time.Sleep(150 * time.Millisecond)
	if rx.count() != 0 {
		t.Fatal("acked before the debounce: no wake expected")
	}
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "b"})
	until(t, func() bool { return rx.count() == 3 })
	h.Waker.Idle()
	if rx.count() != 3 {
		t.Fatal("1 try + 2 retries on 503", rx.count())
	}
	if r, _ := h.Hub.Resident(h.residentID("grok")); r.LastWake.OK {
		t.Fatal("last wake must be a failure")
	}
	mu.Lock()
	mode = 401
	mu.Unlock()
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "c"})
	until(t, func() bool { return rx.count() == 4 })
	h.Waker.Idle()
	if rx.count() != 4 {
		t.Fatal("401 must not be retried", rx.count())
	}
}

func TestClaudeRoutineWake(t *testing.T) {
	rx := newReceiver(t, func(got) (int, any) {
		return 200, map[string]any{"type": "routine_fire", "claude_code_session_id": "cse_1", "claude_code_session_url": "https://claude.ai/code/x"}
	})
	h := start(t, withWake(func(c *server.Config) { c.Wake.ClaudeAPIBase = rx.URL; c.Wake.MinInterval = gaps(0) }))
	addResident(t, h, "claude", &hub.Wake{Type: "claude_routine", RoutineID: "trig_abc", Token: "sk-ant-oat01-x"})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("claude"), Title: "Review PR"})
	until(t, func() bool { return rx.count() == 1 })
	g := rx.all()[0]
	if g.Path != "/v1/claude_code/routines/trig_abc/fire" || g.Header.Get("Authorization") != "Bearer sk-ant-oat01-x" || g.Header.Get("anthropic-version") == "" {
		t.Fatal(g.Path, g.Header)
	}
	if !strings.Contains(g.JSON["text"].(string), "Review PR") {
		t.Fatal(g.JSON)
	}
	until(t, func() bool {
		r, _ := h.Hub.Resident(h.residentID("claude"))
		return r.LastWake != nil && r.LastWake.Detail == "session cse_1"
	})
}

func TestHcAndCommandWakes(t *testing.T) {
	var mu sync.Mutex
	type call struct {
		argv  []string
		stdin string
	}
	var calls []call
	h := start(t, withWake(func(c *server.Config) {
		c.Wake.MinInterval = gaps(0)
		c.Wake.Run = func(_ context.Context, argv []string, stdin string) (int, string) {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, call{argv, stdin})
			return 0, ""
		}
	}))
	addResident(t, h, "codex", &hub.Wake{Type: "hc", Terminal: "raccoon-sleipnir/t42"})
	addResident(t, h, "mail", &hub.Wake{Type: "command", Argv: []string{"msmtp", "me@example.com"}})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("codex"), Title: "Fix flaky test"})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("mail"), Title: "Weekly summary"})
	until(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(calls) == 2 })
	for _, c := range calls {
		switch c.argv[0] {
		case "hc":
			if c.argv[1] != "send" || c.argv[2] != "raccoon-sleipnir/t42" || !strings.Contains(c.argv[3], "Fix flaky test") {
				t.Fatal(c.argv)
			}
		case "msmtp":
			if !strings.Contains(c.stdin, "Weekly summary") {
				t.Fatal(c.stdin)
			}
		default:
			t.Fatal(c.argv)
		}
	}
}

func TestEventsAndNoneResidentsAreNotWoken(t *testing.T) {
	var mu sync.Mutex
	n := 0
	h := start(t, withWake(func(c *server.Config) {
		c.Wake.Run = func(context.Context, []string, string) (int, string) { mu.Lock(); n++; mu.Unlock(); return 0, "" }
	}))
	addResident(t, h, "dots", &hub.Wake{Type: "mcp_events"})
	addResident(t, h, "gemini", &hub.Wake{Type: "none"})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("dots"), Title: "x"})
	_, _ = h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("gemini"), Title: "y"})
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if n != 0 {
		t.Fatal("woken")
	}
	if r, _ := h.Hub.Resident(h.residentID("gemini")); r.LastWake != nil {
		t.Fatal("none resident has a wake record")
	}
}
