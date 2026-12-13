package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/events"
	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/jsonrpc"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func TestReplacementBetweenLiveCheckAndToolCall(t *testing.T) {
	for _, tool := range []string{"inbox", "ack", "task_get", "task_update", "ask_owner", "request_approval", "post_notice", "message_owner", "whoami", "events/poll", "events/subscribe", "events/unsubscribe"} {
		t.Run(tool, func(t *testing.T) {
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
			me, _, err := h.AddResident(hub.ResidentInput{Name: "agent"})
			if err != nil {
				t.Fatal(err)
			}
			checked, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			handler := &Handler{Hub: h, Events: events.New(h, st.DB(), log, events.Options{AllowInsecure: true}), Log: log}
			var result any
			var rpcErr *jsonrpc.Error
			var checkErr error
			var params json.RawMessage
			go func() {
				defer close(done)
				checkErr = h.WithLiveResident(me, func() error { return nil })
				close(checked)
				<-release
				method := "tools/call"
				if strings.HasPrefix(tool, "events/") {
					method = tool
				}
				result, rpcErr = handler.call(httptest.NewRequest("POST", "/mcp", nil), me, jsonrpc.Request{Method: method, Params: params})
			}()
			<-checked
			defer func() { close(release); <-done }()
			if checkErr != nil {
				t.Fatal(checkErr)
			}
			if err := h.RemoveResident(me.ID); err != nil {
				t.Fatal(err)
			}
			replacement, _, err := h.AddResident(hub.ResidentInput{Name: "agent"})
			if err != nil {
				t.Fatal(err)
			}
			task, err := h.Dispatch(hub.DispatchInput{To: replacement.ID, Title: "replacement private task"})
			if err != nil {
				t.Fatal(err)
			}
			items := h.Inbox(replacement.ID, 0, 100)
			params, err = json.Marshal(map[string]any{"name": tool, "arguments": map[string]any{
				"taskId": task.ID, "status": "running", "seqs": []int64{items[len(items)-1].Seq},
				"text": "old request", "action": "old request", "title": "old request",
			}})
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(tool, "events/") {
				const url = "http://callback.example/events"
				secret := "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 32))
				if _, err := st.DB().Exec(`INSERT INTO verified_callbacks (resident, url, at_ms) VALUES (?, ?, ?)`, replacement.ID, url, time.Now().UnixMilli()); err != nil {
					t.Fatal(err)
				}
				if _, err := st.DB().Exec(`INSERT INTO event_subs (id, resident, name, url, secret, expires_ms) VALUES (?, ?, ?, ?, ?, ?)`, "replacement-sub", replacement.ID, events.EventName, url, secret, time.Now().Add(time.Hour).UnixMilli()); err != nil {
					t.Fatal(err)
				}
				params, err = json.Marshal(map[string]any{"name": events.EventName, "cursor": "0", "delivery": map[string]any{"mode": "webhook", "url": url, "secret": secret}})
				if err != nil {
					t.Fatal(err)
				}
			}
			seq := h.Seq()
			release <- struct{}{}
			<-done
			if strings.HasPrefix(tool, "events/") {
				if rpcErr == nil {
					t.Errorf("stale event call succeeded: %v", result)
				}
				var n int
				if err := st.DB().QueryRow(`SELECT COUNT(*) FROM event_subs`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				if n != 1 {
					t.Errorf("stale event call changed replacement subscriptions: count = %d", n)
				}
			} else {
				if rpcErr != nil {
					t.Fatalf("RPC error: %v", rpcErr)
				}
				if result.(map[string]any)["isError"] != true {
					t.Errorf("stale tool succeeded: %v", result)
				}
			}
			if h.Seq() != seq {
				t.Error("stale tool committed a write")
			}
		})
	}
}
