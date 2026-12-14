package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/progamesigner/ravens-rest/internal/hub"
)

func addResident(t *testing.T, h *harness, name string, wake *hub.Wake) string {
	t.Helper()
	_, token, err := h.Hub.AddResident(hub.ResidentInput{Name: name, Wake: wake})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func errCode(r rpcResult) float64 {
	e, _ := r.Body["error"].(map[string]any)
	c, _ := e["code"].(float64)
	return c
}

func TestAuthTransportAndVersions(t *testing.T) {
	h := start(t)
	token := addResident(t, h, "grok", nil)
	if r := h.rpc("", "tools/list", nil); r.Status != 401 || !strings.Contains(r.Header.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("no token: %d %q", r.Status, r.Header.Get("WWW-Authenticate"))
	}
	if r := h.rpc("rr_bad", "tools/list", nil); r.Status != 401 || !strings.Contains(r.Header.Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatalf("bad token: %d", r.Status)
	}
	init := h.rpc(token, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	res := init.Body["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" {
		t.Fatal(res)
	}
	if ext := res["capabilities"].(map[string]any)["extensions"].(map[string]any); ext["io.modelcontextprotocol/events"] == nil {
		t.Fatal("events extension missing")
	}
	if v := h.rpc(token, "initialize", map[string]any{"protocolVersion": "1999-01-01"}).Body["result"].(map[string]any)["protocolVersion"]; v != "2026-07-28" {
		t.Fatal(v)
	}
	do := func(method, body string) int {
		req, _ := http.NewRequest(method, h.mcpURL(), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if s := do("GET", ""); s != 405 {
		t.Fatal("GET", s)
	}
	if s := do("POST", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); s != 202 {
		t.Fatal("notification", s)
	}
	if s := do("POST", `[]`); s != 400 {
		t.Fatal("batch", s)
	}
	if c := errCode(h.rpc(token, "nope/nope", nil)); c != -32601 {
		t.Fatal(c)
	}
}

func TestTokenInPathForNoAuthClients(t *testing.T) {
	h := start(t)
	token := addResident(t, h, "dots", nil)
	call := func(path string) (int, map[string]any) {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`
		res, err := http.Post(h.PublicURL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	status, out := call("/mcp/" + token)
	if status != 200 || out["result"].(map[string]any)["structuredContent"].(map[string]any)["id"] != h.residentID("dots") {
		t.Fatal(status, out)
	}
	if s, _ := call("/mcp/rr_wrong"); s != 401 {
		t.Fatal(s)
	}
	if s, _ := call("/mcp/" + token + "/extra"); s != 404 {
		t.Fatal(s)
	}
}

func TestResidentWorksATaskThroughTools(t *testing.T) {
	h := start(t)
	token := addResident(t, h, "grok", nil)
	var names []string
	for _, tl := range h.rpc(token, "tools/list", nil).Body["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	want := []string{"inbox", "ack", "task_update", "ask_owner", "request_approval", "post_notice", "message_owner", "task_get", "whoami"}
	if !reflect.DeepEqual(names, want) {
		t.Fatal(names)
	}
	task, _ := h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "Draft a reply", Body: "to Alice"})
	inbox := structured(h.tool(token, "inbox", map[string]any{}))
	item := inbox["items"].([]any)[0].(map[string]any)
	if item["taskId"] != task.ID {
		t.Fatal(item)
	}
	h.tool(token, "ack", map[string]any{"seqs": []any{item["seq"]}})
	h.tool(token, "task_update", map[string]any{"taskId": task.ID, "status": "running"})
	q := structured(h.tool(token, "ask_owner", map[string]any{"text": "Formal tone?", "options": []string{"formal", "casual"}, "taskId": task.ID}))
	if _, err := h.Hub.AnswerQuestion(q["id"].(string), "casual"); err != nil {
		t.Fatal(err)
	}
	next := structured(h.tool(token, "inbox", map[string]any{"cursor": inbox["cursor"]}))
	ans := next["items"].([]any)[0].(map[string]any)
	if ans["kind"] != "answer" || ans["text"] != "casual" {
		t.Fatal(ans)
	}
	ap := structured(h.tool(token, "request_approval", map[string]any{"action": "send reply to Alice", "taskId": task.ID}))
	if n := h.Hub.NeedsYou(timeNow()); n[0].ID != ap["id"] {
		t.Fatal(n)
	}
	h.tool(token, "task_update", map[string]any{"taskId": task.ID, "status": "completed", "result": "sent"})
	if got, _ := h.Hub.Task(task.ID); got.Status != "completed" {
		t.Fatal(got)
	}
	errRes := h.tool(token, "task_update", map[string]any{"taskId": task.ID, "status": "running"})
	if errRes["isError"] != true || !strings.Contains(errRes["content"].([]any)[0].(map[string]any)["text"].(string), "conflict") {
		t.Fatal(errRes)
	}
	if who := structured(h.tool(token, "whoami", map[string]any{})); who["id"] != h.residentID("grok") {
		t.Fatal(who)
	}
}

func TestFreshSessionRecoversTaskContext(t *testing.T) {
	h := start(t)
	token := addResident(t, h, "grok", nil)
	task, _ := h.Hub.Dispatch(hub.DispatchInput{To: h.residentID("grok"), Title: "Write a haiku"})
	h.tool(token, "task_update", map[string]any{"taskId": task.ID, "status": "completed", "result": "Black wings turn home"})
	q := structured(h.tool(token, "ask_owner", map[string]any{"text": "Post it?", "options": []string{"yes", "no"}, "taskId": task.ID}))
	_, _ = h.Hub.AnswerQuestion(q["id"].(string), "yes")
	var answer map[string]any
	for _, it := range structured(h.tool(token, "inbox", map[string]any{}))["items"].([]any) {
		if m := it.(map[string]any); m["kind"] == "answer" {
			answer = m
		}
	}
	want := map[string]any{"id": task.ID, "title": "Write a haiku", "status": "completed", "result": "Black wings turn home"}
	if !reflect.DeepEqual(answer["task"], want) {
		t.Fatal(answer["task"])
	}
	if got := structured(h.tool(token, "task_get", map[string]any{"taskId": task.ID})); got["result"] != "Black wings turn home" {
		t.Fatal(got)
	}
	if h.tool(token, "task_get", map[string]any{"taskId": "T-99"})["isError"] != true {
		t.Fatal("missing task must be an error")
	}
	other := addResident(t, h, "other", nil)
	if h.tool(other, "task_get", map[string]any{"taskId": task.ID})["isError"] != true {
		t.Fatal("only your own tasks")
	}
}

func TestIdempotentToolRetry(t *testing.T) {
	h := start(t)
	token := addResident(t, h, "grok", nil)
	a := structured(h.tool(token, "post_notice", map[string]any{"title": "x", "idempotencyKey": "k1"}))
	b := structured(h.tool(token, "post_notice", map[string]any{"title": "x", "idempotencyKey": "k1"}))
	if a["id"] != b["id"] || a["replayed"] != false || b["replayed"] != true {
		t.Fatal(a, b)
	}
}

func TestBodyLimit(t *testing.T) {
	h := start(t)
	token := addResident(t, h, "grok", nil)
	req, _ := http.NewRequest("POST", h.mcpURL(), bytes.NewReader(bytes.Repeat([]byte("a"), 2<<20)))
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Fatal(res.StatusCode)
	}
}
