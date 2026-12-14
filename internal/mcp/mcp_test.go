package mcp_test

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

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/jsonrpc"
	"github.com/progamesigner/ravens-rest/internal/mcp"
	"github.com/progamesigner/ravens-rest/internal/oauth"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func newHandler(t *testing.T) (*mcp.Handler, string) {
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
	_, token, err := h.AddResident(hub.ResidentInput{Name: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	return &mcp.Handler{Hub: h, OAuth: oauth.New(h, st.DB(), log, oauth.Config{}), Log: log}, token
}

type gateBody struct {
	io.Reader
	entered chan struct{}
	release chan struct{}
	once    bool
}

func (b *gateBody) Read(p []byte) (int, error) {
	if !b.once {
		b.once = true
		close(b.entered)
		<-b.release
	}
	return b.Reader.Read(p)
}

func (*gateBody) Close() error { return nil }

func TestOldAuthenticatedRequestCannotUseReplacementResident(t *testing.T) {
	for _, tool := range []string{"inbox", "message_owner"} {
		t.Run(tool, func(t *testing.T) {
			h, token := newHandler(t)
			body := &gateBody{
				Reader:  strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{"text":"old request"}}}`),
				entered: make(chan struct{}), release: make(chan struct{}),
			}
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			req.Body = body
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				h.ServeHTTP(rec, req)
				close(done)
			}()
			<-body.entered
			original, _ := h.Hub.Authenticate(token)
			defer func() { close(body.release); <-done }()
			if err := h.Hub.RemoveResident(original.ID); err != nil {
				t.Fatal(err)
			}
			replacement, _, err := h.Hub.AddResident(hub.ResidentInput{Name: "agent"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.Hub.MessageResident(replacement.ID, "replacement private message", ""); err != nil {
				t.Fatal(err)
			}
			seq := h.Hub.Seq()
			body.release <- struct{}{}
			<-done
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "replacement private message") {
				t.Error("old request read the replacement resident's inbox")
			}
			if h.Hub.Seq() != seq {
				t.Error("old request committed a write as the replacement resident")
			}
		})
	}
}

func TestEnvelopeValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields string
		status int
		code   int
	}{
		{"malformed json", `"jsonrpc":`, 400, jsonrpc.ParseError},
		{"old version", `"jsonrpc":"1.0","id":1,`, 400, jsonrpc.InvalidRequest},
		{"missing version", `"id":1,`, 400, jsonrpc.InvalidRequest},
		{"null version", `"jsonrpc":null,"id":1,`, 400, jsonrpc.InvalidRequest},
		{"number version", `"jsonrpc":2,"id":1,`, 400, jsonrpc.InvalidRequest},
		{"object version", `"jsonrpc":{},"id":1,`, 400, jsonrpc.InvalidRequest},
		{"object id", `"jsonrpc":"2.0","id":{},`, 400, jsonrpc.InvalidRequest},
		{"array id", `"jsonrpc":"2.0","id":[],`, 400, jsonrpc.InvalidRequest},
		{"true id", `"jsonrpc":"2.0","id":true,`, 400, jsonrpc.InvalidRequest},
		{"false id", `"jsonrpc":"2.0","id":false,`, 400, jsonrpc.InvalidRequest},
		{"invalid notification", `"jsonrpc":"1.0",`, 400, jsonrpc.InvalidRequest},
		{"invalid null id", `"jsonrpc":"1.0","id":null,`, 400, jsonrpc.InvalidRequest},
		{"string id", `"jsonrpc":"2.0","id":"request",`, 200, 0},
		{"empty string id", `"jsonrpc":"2.0","id":"",`, 200, 0},
		{"number id", `"jsonrpc":"2.0","id":-1.5,`, 200, 0},
		{"large number id", `"jsonrpc":"2.0","id":1e999,`, 200, 0},
		{"null id", `"jsonrpc":"2.0","id":null,`, 202, 0},
		{"notification", `"jsonrpc":"2.0",`, 202, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, token := newHandler(t)
			body := `{` + tc.fields + `"method":"tools/call","params":{"name":"message_owner","arguments":{"text":"envelope test"}}}`
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			seq := h.Hub.Seq()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d; body = %s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.code != 0 {
				var resp jsonrpc.Response
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatal(err)
				}
				if resp.Error == nil || resp.Error.Code != tc.code || string(resp.ID) != "null" {
					t.Errorf("invalid envelope response = %s", rec.Body.String())
				}
				if h.Hub.Seq() != seq {
					t.Error("invalid envelope committed a write")
				}
			} else if tc.status == http.StatusOK && h.Hub.Seq() == seq {
				t.Error("valid envelope did not dispatch the tool call")
			}
		})
	}
}

func TestDebugLogShowsNegotiationButNotToolArguments(t *testing.T) {
	handler, token := newHandler(t)
	var logs strings.Builder
	handler.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{"extensions":{"io.modelcontextprotocol/events":{}}},"clientInfo":{"name":"probe"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"message_owner","arguments":{"text":"private words"}}}`,
	} {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(httptest.NewRecorder(), r)
	}
	out := logs.String()
	for _, want := range []string{"method=initialize", "protocolVersion=2026-07-28", "io.modelcontextprotocol/events", "method=notifications/initialized", "name=message_owner", "resident=agent"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "private words") || strings.Contains(out, token) {
		t.Fatalf("log leaks arguments or token:\n%s", out)
	}
}

// ChatGPT looks for capabilities.events (OpenAI's MCP Events guide); the spec names an extension.
func TestEventsAdvertisedWhereChatGPTAndTheSpecLook(t *testing.T) {
	handler, token := newHandler(t)
	for _, method := range []string{"initialize", "server/discover"} {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":{"protocolVersion":"2026-07-28"}}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		var res struct {
			Result struct {
				Capabilities struct {
					Events     map[string]any            `json:"events"`
					Extensions map[string]map[string]any `json:"extensions"`
				} `json:"capabilities"`
			} `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(method, err, w.Body.String())
		}
		c := res.Result.Capabilities
		if c.Events == nil || c.Extensions["io.modelcontextprotocol/events"] == nil {
			t.Fatalf("%s capabilities: %s", method, w.Body.String())
		}
	}
}
