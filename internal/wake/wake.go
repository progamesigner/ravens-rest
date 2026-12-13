// Package wake nudges residents that cannot listen on their own: it batches news per
// resident and keeps each provider under its documented rate limit.
package wake

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/inflight"
	"github.com/progamesigner/ravens-rest/internal/netguard"
	"github.com/progamesigner/ravens-rest/internal/webhooks"
)

// MinInterval spaces wakes from each provider's hourly limit (Grok routines 200/h, Claude routines 30/h).
var MinInterval = map[string]time.Duration{
	"webhook": 18 * time.Second, "claude_routine": 150 * time.Second, "hc": time.Second, "command": 30 * time.Second,
}

// Runner runs a program with text on stdin; hc and command wakes use it.
type Runner func(ctx context.Context, argv []string, stdin string) (code int, out string)

func runProgram(ctx context.Context, argv []string, stdin string) (int, string) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), string(out)
		}
		return 1, err.Error()
	}
	return 0, string(out)
}

type Options struct {
	Debounce      time.Duration
	MinInterval   map[string]time.Duration // overrides
	ClaudeAPIBase string
	Retries       int
	Backoff       func(n int) time.Duration
	Run           Runner
	HTTP          *http.Client
	AllowInsecure bool // permits http and private webhook addresses in tests
}

type Waker struct {
	hub     *hub.Hub
	log     *slog.Logger
	opts    Options
	webhook *http.Client
	gaps    map[string]time.Duration
	mu      sync.Mutex
	timers  map[string]*time.Timer
	last    map[string]time.Time
	wg      inflight.Group
	stopped bool
}

func New(h *hub.Hub, log *slog.Logger, opts Options) *Waker {
	if opts.Debounce == 0 {
		opts.Debounce = 5 * time.Second
	}
	if opts.ClaudeAPIBase == "" {
		opts.ClaudeAPIBase = "https://api.anthropic.com"
	}
	if opts.Backoff == nil {
		opts.Backoff = func(n int) time.Duration { return 500 * time.Millisecond << n }
	}
	if opts.Run == nil {
		opts.Run = runProgram
	}
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	gaps := map[string]time.Duration{}
	for k, v := range MinInterval {
		gaps[k] = v
	}
	for k, v := range opts.MinInterval {
		gaps[k] = v
	}
	w := &Waker{hub: h, log: log, opts: opts, gaps: gaps, timers: map[string]*time.Timer{}, last: map[string]time.Time{}}
	w.webhook = netguard.Client(30 * time.Second)
	if opts.AllowInsecure {
		w.webhook = opts.HTTP
	}
	h.On(func(n hub.Note) {
		if n.Recipient != "" {
			w.Schedule(n.Recipient)
		}
	})
	for _, r := range h.Residents() {
		if h.Unacked(r.ID) > 0 {
			w.Schedule(r.ID)
		}
	}
	return w
}

// Schedule wakes the resident after the debounce, or later if the provider's interval is not up.
func (w *Waker) Schedule(id string) {
	r, err := w.hub.Resident(id)
	if err != nil || r.Wake.Type == "none" || r.Wake.Type == "mcp_events" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped || w.timers[id] != nil {
		return
	}
	last := w.last[id]
	if r.LastWake != nil && r.LastWake.At.After(last) {
		last = r.LastWake.At
	}
	delay := max(w.opts.Debounce, time.Until(last.Add(w.gaps[r.Wake.Type])))
	w.wg.Add()
	w.timers[id] = time.AfterFunc(delay, func() {
		defer w.wg.Done()
		w.mu.Lock()
		delete(w.timers, id)
		stopped := w.stopped
		w.mu.Unlock()
		if !stopped {
			w.fire(id)
		}
	})
}

func (w *Waker) fire(id string) {
	r, err := w.hub.Resident(id)
	if err != nil {
		return
	}
	for attempt := 0; attempt <= w.opts.Retries; attempt++ {
		text, unacked, err := Text(w.hub, r)
		if err != nil || unacked == 0 {
			return
		}
		w.mu.Lock()
		w.last[id] = time.Now()
		w.mu.Unlock()
		ok, detail, retry := w.deliver(r, text, unacked)
		w.hub.RecordWake(id, r.Wake.Type, ok, detail, r)
		w.mu.Lock()
		stopped := w.stopped
		w.mu.Unlock()
		if ok || !retry || stopped {
			return
		}
		time.Sleep(w.opts.Backoff(attempt))
	}
}

func (w *Waker) deliver(r hub.Resident, text string, unacked int) (ok bool, detail string, retry bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wk := r.Wake
	switch wk.Type {
	case "webhook":
		// Grok Bot routines take a bearer key; Standard Webhooks signing is added when a whsec_ secret is set.
		body, _ := json.Marshal(map[string]any{"text": text, "resident": r.ID, "unacked": unacked})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, wk.URL, bytes.NewReader(body))
		if err != nil {
			return false, "config error: invalid webhook URL", false
		}
		if wk.Secret != "" {
			h, err := webhooks.Sign(wk.Secret, "wake_"+r.ID+"_"+strconv.FormatInt(w.hub.Seq(), 10), body, time.Now())
			if err != nil {
				return false, "config error: " + err.Error(), false
			}
			req.Header = h
		}
		if !w.opts.AllowInsecure {
			if err := netguard.CheckURL(ctx, wk.URL); err != nil {
				return false, "config error: webhook URL " + err.Error(), false
			}
		}
		req.Header.Set("content-type", "application/json")
		if wk.Bearer != "" {
			req.Header.Set("authorization", "Bearer "+wk.Bearer)
		}
		res, err := w.webhook.Do(req)
		if err != nil {
			return false, err.Error(), true
		}
		_ = res.Body.Close()
		return res.StatusCode < 300 && res.StatusCode >= 200, "HTTP " + strconv.Itoa(res.StatusCode), res.StatusCode == 429 || res.StatusCode >= 500
	case "claude_routine":
		body, _ := json.Marshal(map[string]string{"text": text})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, w.opts.ClaudeAPIBase+"/v1/claude_code/routines/"+url.PathEscape(wk.RoutineID)+"/fire", bytes.NewReader(body))
		req.Header.Set("authorization", "Bearer "+wk.Token)
		req.Header.Set("anthropic-version", "2026-10-21")
		req.Header.Set("content-type", "application/json")
		res, err := w.opts.HTTP.Do(req)
		if err != nil {
			return false, err.Error(), true
		}
		defer res.Body.Close()
		var out struct {
			SessionID string `json:"claude_code_session_id"`
			Error     struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		_ = json.NewDecoder(res.Body).Decode(&out)
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			return true, "session " + out.SessionID, false
		}
		return false, strings.TrimSpace(fmt.Sprintf("HTTP %d %s", res.StatusCode, out.Error.Type)), res.StatusCode >= 500
	case "hc":
		code, out := w.opts.Run(ctx, []string{"hc", "send", wk.Terminal, text}, "")
		if code == 0 {
			return true, "sent to " + wk.Terminal, false
		}
		return false, fmt.Sprintf("hc exit %d: %s", code, clip(out, 200)), false
	case "command":
		code, out := w.opts.Run(ctx, wk.Argv, text)
		detail := "exit " + strconv.Itoa(code)
		if out = strings.TrimSpace(out); out != "" {
			detail += ": " + clip(out, 200)
		}
		return code == 0, detail, code != 0
	}
	return false, "no wake for " + wk.Type, false
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Stop drops pending wakes and waits for running ones.
func (w *Waker) Stop() {
	w.mu.Lock()
	w.stopped = true
	for id, t := range w.timers {
		if t.Stop() {
			w.wg.Done()
		}
		delete(w.timers, id)
	}
	w.mu.Unlock()
	w.wg.Wait()
}

// Idle waits until nothing is scheduled or running (tests).
func (w *Waker) Idle() { w.wg.Wait() }

// Text is what a woken resident reads: how much is new, the newest item, and what to do.
func Text(h *hub.Hub, r hub.Resident) (string, int, error) {
	items, count, err := h.InboxFor(r, 0, 1<<30)
	if err != nil {
		return "", 0, err
	}
	var unacked []hub.Item
	for _, it := range items {
		if !it.Acked {
			unacked = append(unacked, it)
		}
	}
	lines := []string{fmt.Sprintf("Raven's Rest: %d new item(s) for %s.", len(unacked), r.Name)}
	if len(unacked) > 0 {
		n := unacked[len(unacked)-1]
		s := n.Kind
		if n.TaskID != "" {
			s += " " + n.TaskID
		}
		if n.Title != "" {
			s += ` "` + n.Title + `"`
		}
		lines = append(lines, "Newest: "+s+": "+clip(n.Text, 1500))
	}
	lines = append(lines, "Use the ravens MCP tools: call inbox to read everything, ack what you have read, then report with task_update, ask_owner or request_approval.")
	return strings.Join(lines, "\n"), count, nil
}
