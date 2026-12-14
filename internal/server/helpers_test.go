package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/server"
	"github.com/progamesigner/ravens-rest/internal/wake"
)

type harness struct {
	*server.Server
	t   *testing.T
	ids atomic.Int64
}

type opt func(*server.Config)

func start(t *testing.T, opts ...opt) *harness {
	t.Helper()
	cfg := server.Config{
		DataDir: t.TempDir(), PublicAddr: "127.0.0.1:0", OwnerAddr: "127.0.0.1:0", AllowInsecure: true,
		Wake:          wake.Options{Debounce: 30 * time.Millisecond, Retries: 1, Backoff: func(int) time.Duration { return 10 * time.Millisecond }},
		EventsBackoff: func(int) time.Duration { return 10 * time.Millisecond },
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, o := range opts {
		o(&cfg)
	}
	s, err := server.Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &harness{Server: s, t: t}
}

func (h *harness) mcpURL() string { return h.PublicURL + "/mcp" }

type rpcResult struct {
	Status int
	Header http.Header
	Body   map[string]any
}

func (h *harness) rpc(token, method string, params any, headers ...string) rpcResult {
	h.t.Helper()
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": h.ids.Add(1), "method": method, "params": params})
	req, _ := http.NewRequest("POST", h.mcpURL(), bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	out := rpcResult{Status: res.StatusCode, Header: res.Header}
	_ = json.NewDecoder(res.Body).Decode(&out.Body)
	return out
}

// tool calls a tool and returns its result object.
func (h *harness) tool(token, name string, args any) map[string]any {
	h.t.Helper()
	r := h.rpc(token, "tools/call", map[string]any{"name": name, "arguments": args})
	res, ok := r.Body["result"].(map[string]any)
	if !ok {
		h.t.Fatalf("tools/call %s: %v", name, r.Body)
	}
	return res
}

func structured(res map[string]any) map[string]any {
	m, _ := res["structuredContent"].(map[string]any)
	return m
}

func (h *harness) owner(method, path string, in any, token ...string) (int, map[string]any) {
	h.t.Helper()
	var body io.Reader
	if in != nil {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.OwnerURL+path, body)
	tok := h.OwnerToken
	if len(token) > 0 {
		tok = token[0]
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

type got struct {
	Header http.Header
	Body   []byte
	Path   string
	JSON   map[string]any
}

// receiver records requests; reply decides each response.
type receiver struct {
	*httptest.Server
	mu  sync.Mutex
	got []got
}

func newReceiver(t *testing.T, reply func(g got) (int, any)) *receiver {
	rx := &receiver{}
	rx.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, _ := io.ReadAll(r.Body)
		g := got{Header: r.Header.Clone(), Body: body, Path: r.URL.Path}
		_ = json.Unmarshal(body, &g.JSON)
		rx.mu.Lock()
		rx.got = append(rx.got, g)
		rx.mu.Unlock()
		status, out := 200, any(map[string]any{})
		if reply != nil {
			status, out = reply(g)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(rx.Close)
	return rx
}

func (rx *receiver) all() []got {
	rx.mu.Lock()
	defer rx.mu.Unlock()
	return append([]got(nil), rx.got...)
}

func (rx *receiver) count() int { return len(rx.all()) }

func until(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func challengeEcho(g got) (int, any) {
	if g.JSON["type"] == "verification" {
		return 200, map[string]any{"challenge": g.JSON["challenge"]}
	}
	return 200, map[string]any{}
}

func (h *harness) residentID(name string) string {
	h.t.Helper()
	for _, r := range h.Hub.Residents() {
		if r.Name == name {
			return r.ID
		}
	}
	h.t.Fatalf("no resident named %q", name)
	return ""
}
