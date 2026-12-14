// Package mcp serves residents over MCP Streamable HTTP: tools to read their inbox and
// report back, and the events extension. It is stateless: no session id, no server stream.
package mcp

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/progamesigner/ravens-rest/internal/events"
	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/jsonrpc"
	"github.com/progamesigner/ravens-rest/internal/oauth"
)

var ProtocolVersions = []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const instructions = `You are a resident of Raven's Rest, the owner's hub for AI assistants.
The owner dispatches tasks to you here and you report back here.
1. Call inbox to read new items (tasks, messages, answers, approval decisions); ack the seqs you have handled.
2. Replies carry a task summary; task_get reads a task in full. For each task: task_update status running when you start, completed with a result when done, failed with a note if you cannot.
3. Need a decision? ask_owner. About to act outside (send, buy, delete, publish)? request_approval and wait for the decision in your inbox.
4. Found something the owner should see? post_notice. Plain update? message_owner.
Retry-safe: pass the same idempotencyKey when you retry a write.`

var routed = []string{"events/poll", "events/stream", "events/subscribe", "events/unsubscribe"}

var tools = json.RawMessage(`[
{"name":"inbox","description":"Read your inbox after a cursor (exclusive). Items: task, message, answer, decision, task_update. Persist the returned cursor after handling items; delivery is at least once.",
 "inputSchema":{"type":"object","properties":{"cursor":{"type":"integer","description":"seq of the last item you handled; omit for all"},"limit":{"type":"integer","minimum":1,"maximum":100}}},"annotations":{"readOnlyHint":true}},
{"name":"ack","description":"Mark inbox items as received (not done). The owner sees them as received.",
 "inputSchema":{"type":"object","properties":{"seqs":{"type":"array","items":{"type":"integer"},"minItems":1}},"required":["seqs"]}},
{"name":"task_update","description":"Update one of your tasks: received, running, waiting (blocked on the owner), completed (with result), failed or cancelled (with note).",
 "inputSchema":{"type":"object","properties":{"taskId":{"type":"string"},"status":{"type":"string","enum":["received","running","waiting","completed","failed","cancelled"]},"note":{"type":"string"},"result":{"type":"string"}},"required":["taskId","status"]}},
{"name":"ask_owner","description":"Ask the owner a question. With options, the answer is exactly one of them. The answer arrives in your inbox.",
 "inputSchema":{"type":"object","properties":{"text":{"type":"string"},"options":{"type":"array","items":{"type":"string"},"minItems":2,"maxItems":8},"taskId":{"type":"string"},"idempotencyKey":{"type":"string"}},"required":["text"]}},
{"name":"request_approval","description":"Ask the owner to approve one action before you take it (sending, paying, deleting, publishing). The decision arrives in your inbox; never act without approve.",
 "inputSchema":{"type":"object","properties":{"action":{"type":"string"},"detail":{"type":"string"},"taskId":{"type":"string"},"ttlMinutes":{"type":"integer","minimum":5,"maximum":10080},"idempotencyKey":{"type":"string"}},"required":["action"]}},
{"name":"post_notice","description":"Put something on the owner's notice board: an email, alert or finding the owner should see.",
 "inputSchema":{"type":"object","properties":{"title":{"type":"string"},"body":{"type":"string"},"url":{"type":"string"},"idempotencyKey":{"type":"string"}},"required":["title"]}},
{"name":"message_owner","description":"Send the owner a short message, optionally about a task.",
 "inputSchema":{"type":"object","properties":{"text":{"type":"string"},"taskId":{"type":"string"},"idempotencyKey":{"type":"string"}},"required":["text"]}},
{"name":"task_get","description":"Read one of your tasks in full: title, body, status, note and result.",
 "inputSchema":{"type":"object","properties":{"taskId":{"type":"string"}},"required":["taskId"]},"annotations":{"readOnlyHint":true}},
{"name":"whoami","description":"Who you are here, how you are woken, your open tasks and unread count.",
 "inputSchema":{"type":"object","properties":{}},"annotations":{"readOnlyHint":true}}
]`)

type Handler struct {
	Hub    *hub.Hub
	Events *events.Events
	OAuth  *oauth.Server
	Log    *slog.Logger
}

// ServeHTTP handles POST /mcp (bearer: resident token or OAuth access token) and POST /mcp/{token}.
// The path form is for clients whose only choice besides OAuth is "no authentication";
// the token then shows up in URLs and logs.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "stream not supported", http.StatusMethodNotAllowed)
		return
	}
	unauthorized := func() {
		if r.PathValue("token") != "" {
			http.Error(w, `{"error":"invalid_token"}`, http.StatusUnauthorized)
			return
		}
		h.OAuth.Challenge(w, r, r.Header.Get("Authorization") != "")
	}
	me, ok := h.authenticate(r)
	if !ok {
		unauthorized()
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if v != nil {
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	if t := strings.TrimSpace(string(body)); strings.HasPrefix(t, "[") {
		reply(http.StatusBadRequest, jsonrpc.Response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: jsonrpc.Errorf(jsonrpc.InvalidRequest, "batches are not supported", nil)})
		return
	}
	if !json.Valid(body) {
		reply(http.StatusBadRequest, jsonrpc.Response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: jsonrpc.Errorf(jsonrpc.ParseError, "parse error", nil)})
		return
	}
	var req jsonrpc.Request
	if err := json.Unmarshal(body, &req); err != nil || !req.ValidEnvelope() {
		reply(http.StatusBadRequest, jsonrpc.Response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: jsonrpc.Errorf(jsonrpc.InvalidRequest, "invalid request", nil)})
		return
	}
	h.logRequest(r, me, req)
	if slices.Contains(routed, req.Method) && r.Header.Get("Mcp-Name") != "" {
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if r.Header.Get("Mcp-Name") != p.Name {
			reply(http.StatusBadRequest, jsonrpc.Response{JSONRPC: "2.0", ID: idOrNull(req.ID), Error: jsonrpc.Errorf(jsonrpc.HeaderMismatch, "HeaderMismatch", nil)})
			return
		}
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		reply(http.StatusAccepted, nil) // a notification or a response
		return
	}
	if err := h.Hub.WithLiveResident(me, func() error { return nil }); err != nil {
		unauthorized()
		return
	}
	result, rpcErr := h.call(r, me, req)
	resp := jsonrpc.Response{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rpcErr}
	reply(http.StatusOK, resp)
}

// logRequest records which methods a client calls, to see how it negotiates; never tool arguments.
func (h *Handler) logRequest(r *http.Request, me hub.Resident, req jsonrpc.Request) {
	if !h.Log.Enabled(r.Context(), slog.LevelDebug) {
		return
	}
	attrs := []any{"method", req.Method, "resident", me.Name, "notification", len(req.ID) == 0 || string(req.ID) == "null"}
	var p struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Capabilities    json.RawMessage `json:"capabilities"`
		ClientInfo      json.RawMessage `json:"clientInfo"`
		Name            string          `json:"name"`
	}
	_ = json.Unmarshal(req.Params, &p)
	switch req.Method {
	case "initialize":
		attrs = append(attrs, "protocolVersion", p.ProtocolVersion, "capabilities", string(p.Capabilities), "clientInfo", string(p.ClientInfo))
	case "tools/call", "events/subscribe", "events/poll", "events/unsubscribe":
		attrs = append(attrs, "name", p.Name)
	}
	h.Log.Debug("mcp request", attrs...)
}

func idOrNull(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func (h *Handler) authenticate(r *http.Request) (hub.Resident, bool) {
	if t := r.PathValue("token"); t != "" {
		if !strings.HasPrefix(t, "rr_") {
			return hub.Resident{}, false
		}
		return h.Hub.Authenticate(t)
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	token = strings.TrimSpace(token)
	if !ok || token == "" {
		return hub.Resident{}, false
	}
	if strings.HasPrefix(token, "rr_") {
		return h.Hub.Authenticate(token)
	}
	return h.OAuth.Authenticate(r, token)
}

func serverInfo() map[string]any {
	return map[string]any{"name": "ravens-rest", "title": "Raven's Rest", "version": "0.2.0"}
}

func capabilities() map[string]any {
	// ChatGPT reads capabilities.events (OpenAI's MCP Events guide); the draft spec names an extension.
	return map[string]any{"tools": map[string]any{"listChanged": false}, "events": map[string]any{}, "extensions": map[string]any{events.Extension: map[string]any{}}}
}

func (h *Handler) call(r *http.Request, me hub.Resident, req jsonrpc.Request) (any, *jsonrpc.Error) {
	var rpcErr *jsonrpc.Error
	params := req.Params
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	complete := func(m map[string]any, err error) (any, *jsonrpc.Error) {
		if err != nil {
			if errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			h.Log.Error("rpc", "method", req.Method, "err", err)
			return nil, jsonrpc.Errorf(jsonrpc.Internal, "internal error", nil)
		}
		m["resultType"] = "complete"
		return m, nil
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p)
		v := ProtocolVersions[0]
		if slices.Contains(ProtocolVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{"protocolVersion": v, "capabilities": capabilities(), "serverInfo": serverInfo(), "instructions": instructions}, nil
	case "server/discover":
		return map[string]any{"resultType": "complete", "supportedVersions": ProtocolVersions, "capabilities": capabilities(), "serverInfo": serverInfo(), "instructions": instructions}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, jsonrpc.Errorf(jsonrpc.InvalidParams, "bad params", nil)
		}
		if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
			p.Arguments = json.RawMessage("{}")
		}
		out, err := h.tool(me, p.Name, p.Arguments)
		if err != nil {
			var he *hub.Error
			if errors.As(err, &he) {
				return map[string]any{"content": []map[string]string{{"type": "text", "text": he.Error()}}, "isError": true}, nil
			}
			if errors.As(err, &rpcErr) {
				return nil, rpcErr
			}
			h.Log.Error("tool", "name", p.Name, "err", err)
			return nil, jsonrpc.Errorf(jsonrpc.Internal, "internal error", nil)
		}
		text, _ := json.Marshal(out)
		return map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "structuredContent": out, "isError": false}, nil
	case "events/list":
		return complete(h.Events.List(), nil)
	case "events/poll", "events/subscribe", "events/unsubscribe":
		var p events.Params
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, jsonrpc.Errorf(jsonrpc.InvalidParams, "bad params", nil)
		}
		switch req.Method {
		case "events/poll":
			return complete(h.Events.Poll(me.ID, p, me))
		case "events/subscribe":
			return complete(h.Events.Subscribe(r.Context(), me.ID, p, me))
		default:
			return complete(h.Events.Unsubscribe(r.Context(), me.ID, p, me))
		}
	}
	return nil, jsonrpc.Errorf(jsonrpc.MethodNotFound, "method not found: "+req.Method, nil)
}

// withReplayed adds the replayed flag to an entity's JSON form.
func withReplayed(v any, replayed bool) map[string]any {
	raw, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["replayed"] = replayed
	return m
}

func decode[T any](args json.RawMessage) (T, error) {
	var v T
	if err := json.Unmarshal(args, &v); err != nil {
		return v, &hub.Error{Code: "invalid", Message: "arguments do not match the tool's schema"}
	}
	return v, nil
}

func (h *Handler) tool(me hub.Resident, name string, args json.RawMessage) (any, error) {
	switch name {
	case "inbox":
		a, err := decode[struct {
			Cursor *int64 `json:"cursor"`
			Limit  int    `json:"limit"`
		}](args)
		if err != nil {
			return nil, err
		}
		var after int64
		if a.Cursor != nil {
			after = *a.Cursor
		}
		limit := a.Limit
		if limit <= 0 {
			limit = 50
		}
		limit = min(limit, 100)
		items, unacked, err := h.Hub.InboxFor(me, after, limit)
		if err != nil {
			return nil, err
		}
		cursor := after
		if len(items) > 0 {
			cursor = items[len(items)-1].Seq
		}
		if items == nil {
			items = []hub.Item{}
		}
		return map[string]any{"items": items, "cursor": cursor, "unacked": unacked}, nil
	case "ack":
		a, err := decode[struct {
			Seqs []int64 `json:"seqs"`
		}](args)
		if err != nil {
			return nil, err
		}
		n, err := h.Hub.Ack(me.ID, a.Seqs, me)
		return map[string]any{"acked": n}, err
	case "task_update":
		a, err := decode[hub.TaskUpdate](args)
		if err != nil {
			return nil, err
		}
		return h.Hub.UpdateTask(me.ID, a, me)
	case "ask_owner":
		a, err := decode[hub.AskInput](args)
		if err != nil {
			return nil, err
		}
		q, replayed, err := h.Hub.AskOwner(me.ID, a, me)
		return withReplayed(q, replayed), err
	case "request_approval":
		a, err := decode[hub.ApprovalInput](args)
		if err != nil {
			return nil, err
		}
		ap, replayed, err := h.Hub.RequestApproval(me.ID, a, me)
		return withReplayed(ap, replayed), err
	case "post_notice":
		a, err := decode[hub.NoticeInput](args)
		if err != nil {
			return nil, err
		}
		n, replayed, err := h.Hub.PostNotice(me.ID, a, me)
		return withReplayed(n, replayed), err
	case "message_owner":
		a, err := decode[hub.MessageInput](args)
		if err != nil {
			return nil, err
		}
		m, replayed, err := h.Hub.MessageOwner(me.ID, a, me)
		return withReplayed(m, replayed), err
	case "task_get":
		a, err := decode[struct {
			TaskID string `json:"taskId"`
		}](args)
		if err != nil {
			return nil, err
		}
		return h.Hub.TaskFor(me.ID, a.TaskID, me)
	case "whoami":
		tasks, unacked, err := h.Hub.StatusFor(me)
		if err != nil {
			return nil, err
		}
		open := []map[string]string{}
		for _, t := range tasks {
			open = append(open, map[string]string{"id": t.ID, "title": t.Title, "status": t.Status})
		}
		return map[string]any{"id": me.ID, "name": me.Name, "kind": me.Kind, "wake": me.Wake.Type, "unacked": unacked, "openTasks": open, "now": time.Now().UTC()}, nil
	}
	return nil, jsonrpc.Errorf(jsonrpc.InvalidParams, "unknown tool "+name, nil)
}
