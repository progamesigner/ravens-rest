package server_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestOwnerAPINeedsTheOwnerToken(t *testing.T) {
	h := start(t)
	token := addResident(t, h, "grok", nil)
	if s, _ := h.owner("GET", "/api/state", nil, "ro_wrong"); s != 401 {
		t.Fatal(s)
	}
	if s, _ := h.owner("GET", "/api/state", nil, token); s != 401 {
		t.Fatal("resident tokens must not work on the owner API", s)
	}
	if s, _ := h.owner("GET", "/api/state", nil); s != 200 {
		t.Fatal(s)
	}
}

func TestSnapshotHasNoSecrets(t *testing.T) {
	h := start(t)
	h.owner("POST", "/api/residents", map[string]any{"name": "grok", "wake": map[string]any{"type": "webhook", "url": "https://example.com/hook", "bearer": "SECRET_BEARER", "secret": secret(t)}})
	h.owner("POST", "/api/residents", map[string]any{"name": "claude", "wake": map[string]any{"type": "claude_routine", "routineId": "trig_1", "token": "SECRET_ROUTINE"}})
	_, state := h.owner("GET", "/api/state", nil)
	raw, _ := json.Marshal(state)
	for _, needle := range []string{"SECRET_BEARER", "SECRET_ROUTINE", "whsec_", "tokenHash", "TokenHash"} {
		if strings.Contains(string(raw), needle) {
			t.Error("snapshot leaks", needle)
		}
	}
	if !strings.Contains(string(raw), "example.com/hook") {
		t.Fatal("wake url missing")
	}
}

func TestOwnerLoop(t *testing.T) {
	h := start(t)
	status, add := h.owner("POST", "/api/residents", map[string]any{"name": "grok", "kind": "grok_bot"})
	token, _ := add["token"].(string)
	if status != 201 || !strings.HasPrefix(token, "rr_") {
		t.Fatal(status, add)
	}
	_, task := h.owner("POST", "/api/tasks", map[string]any{"to": h.residentID("grok"), "title": "Find flights"})
	if s, _ := h.owner("POST", "/api/tasks", map[string]any{"to": "ghost", "title": "x"}); s != 404 {
		t.Fatal(s)
	}
	q := structured(h.tool(token, "ask_owner", map[string]any{"text": "Budget?", "options": []string{"low", "high"}}))
	ap := structured(h.tool(token, "request_approval", map[string]any{"action": "book flight"}))
	n := structured(h.tool(token, "post_notice", map[string]any{"title": "Price drop"}))
	_, state := h.owner("GET", "/api/state", nil)
	var kinds []string
	for _, x := range state["needsYou"].([]any) {
		kinds = append(kinds, x.(map[string]any)["kind"].(string))
	}
	if strings.Join(kinds, ",") != "question,approval,notice" {
		t.Fatal(kinds)
	}
	if u := state["residents"].([]any)[0].(map[string]any)["unacked"]; u != float64(1) {
		t.Fatal(u)
	}
	expect := func(method, path string, body any, want int) {
		t.Helper()
		if s, out := h.owner(method, path, body); s != want {
			t.Fatalf("%s %s: %d %v", method, path, s, out)
		}
	}
	expect("POST", "/api/questions/"+q["id"].(string)+"/answer", map[string]any{"answer": "mid"}, 400)
	expect("POST", "/api/questions/"+q["id"].(string)+"/answer", map[string]any{"answer": "low"}, 200)
	expect("POST", "/api/questions/"+q["id"].(string)+"/answer", map[string]any{"answer": "low"}, 409)
	expect("POST", "/api/approvals/"+ap["id"].(string)+"/decide", map[string]any{"decision": "approve"}, 200)
	expect("POST", "/api/notices/"+n["id"].(string)+"/dismiss", nil, 200)
	h.tool(token, "task_update", map[string]any{"taskId": task["id"], "status": "completed", "result": "BR123"})
	expect("POST", "/api/tasks/"+task["id"].(string)+"/status", map[string]any{"status": "queued", "note": "cheaper please"}, 200)
	if _, s := h.owner("GET", "/api/state", nil); len(s["needsYou"].([]any)) != 0 {
		t.Fatal(s["needsYou"])
	}
	expect("GET", "/api/nope", nil, 404)
}

func TestWaitLongPolls(t *testing.T) {
	h := start(t)
	_, s := h.owner("GET", "/api/state", nil)
	seq := int64(s["seq"].(float64))
	started := time.Now()
	go func() { time.Sleep(150 * time.Millisecond); addResident(t, h, "late", nil) }()
	_, r := h.owner("GET", "/api/wait?since="+itoa(seq)+"&timeout=10", nil)
	if int64(r["seq"].(float64)) <= seq || time.Since(started) > 3*time.Second {
		t.Fatal(r, time.Since(started))
	}
	t0 := time.Now()
	_, idle := h.owner("GET", "/api/wait?since="+itoa(int64(r["seq"].(float64)))+"&timeout=1", nil)
	if idle["seq"] != r["seq"] || time.Since(t0) < 900*time.Millisecond {
		t.Fatal("must time out when nothing happens")
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestOwnerBodySizeLimit(t *testing.T) {
	for _, extra := range []string{"", " ", "!"} {
		t.Run("extra="+extra, func(t *testing.T) {
			h := start(t)
			prefix := `{"name":"app"}`
			raw := prefix + strings.Repeat(" ", (1<<20)-len(prefix)) + extra
			req, err := http.NewRequest("POST", h.OwnerURL+"/api/residents", strings.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+h.OwnerToken)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			want := http.StatusCreated
			if extra != "" {
				want = http.StatusRequestEntityTooLarge
			}
			if res.StatusCode != want {
				t.Fatalf("status: %d, want %d", res.StatusCode, want)
			}
			if extra != "" && len(h.Hub.Residents()) != 0 {
				t.Fatal("oversized request created a resident")
			}
		})
	}
}

func TestOwnerRejectsCallerSuppliedResidentID(t *testing.T) {
	h := start(t)
	if status, out := h.owner("POST", "/api/residents", map[string]any{"id": "chosen", "name": "Same"}); status != 400 || out["error"] != "invalid" {
		t.Fatalf("caller id accepted: %d %v", status, out)
	}
	if len(h.Hub.Residents()) != 0 {
		t.Fatal("invalid create added a resident")
	}
}
