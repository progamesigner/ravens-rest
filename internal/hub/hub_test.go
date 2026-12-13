package hub_test

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func open(t *testing.T, path string) *hub.Hub {
	t.Helper()
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h, err := hub.New(context.Background(), st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func newHub(t *testing.T) *hub.Hub { return open(t, filepath.Join(t.TempDir(), "ravens.db")) }

func code(err error) string {
	if err == nil {
		return "ok"
	}
	if e, ok := err.(*hub.Error); ok {
		return e.Code
	}
	return err.Error()
}

func add(t *testing.T, h *hub.Hub, name string) string {
	t.Helper()
	r, token, err := h.AddResident(hub.ResidentInput{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	_ = r
	return token
}

func ptr(s string) *string { return &s }

func TestRemoveLiveResidentGuardsGeneration(t *testing.T) {
	h := newHub(t)
	original, _, err := h.AddResident(hub.ResidentInput{Name: "app"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateResident(original.ID, hub.ResidentPatch{Name: ptr("renamed")}); err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveLiveResident(original); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Resident(original.ID); !hub.IsCode(err, "not_found") {
		t.Fatalf("resident remains after removal: %v", err)
	}
	replacement, _, err := h.AddResident(hub.ResidentInput{ID: original.ID, Name: "replacement"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveLiveResident(original); !hub.IsCode(err, "not_found") {
		t.Fatalf("remove stale generation: %v", err)
	}
	if got, err := h.Resident(original.ID); err != nil || got.Name != replacement.Name {
		t.Fatalf("replacement changed: %+v, %v", got, err)
	}
}

func TestDispatchLandsInInboxAndAckMarksReceived(t *testing.T) {
	h := newHub(t)
	r, _, err := h.AddResident(hub.ResidentInput{Name: "Grok", Kind: "grok_bot"})
	if err != nil || r.ID != "grok" {
		t.Fatalf("resident %+v %v", r, err)
	}
	task, err := h.Dispatch(hub.DispatchInput{To: "grok", Title: "Summarize inbox", Body: "last 2 hours"})
	if err != nil || task.ID != "T-1" {
		t.Fatalf("task %+v %v", task, err)
	}
	items := h.Inbox("grok", 0, 100)
	if len(items) != 1 || items[0].Kind != "task" || h.Unacked("grok") != 1 {
		t.Fatalf("inbox %+v", items)
	}
	if n, _ := h.Ack("grok", []int64{items[0].Seq, 9999}); n != 1 {
		t.Fatalf("acked %d, unknown seqs must be ignored", n)
	}
	if h.Unacked("grok") != 0 {
		t.Fatal("still unacked")
	}
	if n, _ := h.Ack("grok", []int64{items[0].Seq}); n != 0 {
		t.Fatal("acking twice must record nothing")
	}
}

func TestResidentsUpdateOnlyTheirOwnOpenTasks(t *testing.T) {
	h := newHub(t)
	add(t, h, "a")
	add(t, h, "b")
	task, _ := h.Dispatch(hub.DispatchInput{To: "a", Title: "x"})
	if c := code2(h.UpdateTask("b", hub.TaskUpdate{TaskID: task.ID, Status: "running"})); c != "forbidden" {
		t.Fatal(c)
	}
	if c := code2(h.UpdateTask("a", hub.TaskUpdate{TaskID: task.ID, Status: "queued"})); c != "invalid" {
		t.Fatal(c)
	}
	if _, err := h.UpdateTask("a", hub.TaskUpdate{TaskID: task.ID, Status: "completed", Result: ptr("done")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.Task(task.ID); *got.Result != "done" {
		t.Fatal(got)
	}
	if c := code2(h.UpdateTask("a", hub.TaskUpdate{TaskID: task.ID, Status: "running"})); c != "conflict" {
		t.Fatal(c)
	}
}

func code2[T any](_ T, err error) string { return code(err) }

func TestOwnerReopensOnlyFinishedTasks(t *testing.T) {
	h := newHub(t)
	add(t, h, "a")
	task, _ := h.Dispatch(hub.DispatchInput{To: "a", Title: "x"})
	if c := code2(h.OwnerSetTask(task.ID, "queued", "")); c != "conflict" {
		t.Fatal(c)
	}
	_, _ = h.UpdateTask("a", hub.TaskUpdate{TaskID: task.ID, Status: "failed", Note: ptr("no access")})
	needs := h.NeedsYou(time.Now())
	if len(needs) != 1 || needs[0].Kind != "task.failed" {
		t.Fatalf("needs %+v", needs)
	}
	if _, err := h.OwnerSetTask(task.ID, "queued", "try again with access"); err != nil {
		t.Fatal(err)
	}
	items := h.Inbox("a", 0, 100)
	if last := items[len(items)-1]; last.Kind != "task_update" {
		t.Fatalf("reopen must be news for the resident: %+v", last)
	}
}

func TestOwnerCancelsFailedTask(t *testing.T) {
	h := newHub(t)
	add(t, h, "a")
	task, _ := h.Dispatch(hub.DispatchInput{To: "a", Title: "x"})
	_, _ = h.UpdateTask("a", hub.TaskUpdate{TaskID: task.ID, Status: "failed", Note: ptr("no access")})
	if _, err := h.OwnerSetTask(task.ID, "cancelled", ""); err != nil {
		t.Fatal(err)
	}
	if needs := h.NeedsYou(time.Now()); len(needs) != 0 {
		t.Fatalf("a cancelled task must leave needs-you: %+v", needs)
	}
	done, _ := h.Dispatch(hub.DispatchInput{To: "a", Title: "y"})
	_, _ = h.UpdateTask("a", hub.TaskUpdate{TaskID: done.ID, Status: "completed", Result: ptr("ok")})
	for _, s := range []string{"cancelled", "completed"} {
		if c := code2(h.OwnerSetTask(done.ID, s, "")); c != "conflict" {
			t.Fatalf("%s on completed: %s", s, c)
		}
	}
}

func TestQuestionsWithOptionsAcceptOnlyAnOption(t *testing.T) {
	h := newHub(t)
	add(t, h, "a")
	q, _, err := h.AskOwner("a", hub.AskInput{Text: "Send now?", Options: []string{"yes", "no"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := h.NeedsYou(time.Now()); n[0].Kind != "question" {
		t.Fatal(n)
	}
	if c := code2(h.AnswerQuestion(q.ID, "maybe")); c != "invalid" {
		t.Fatal(c)
	}
	if _, err := h.AnswerQuestion(q.ID, "yes"); err != nil {
		t.Fatal(err)
	}
	if c := code2(h.AnswerQuestion(q.ID, "no")); c != "conflict" {
		t.Fatal(c)
	}
	items := h.Inbox("a", 0, 100)
	if last := items[len(items)-1]; last.Kind != "answer" || last.Text != "yes" {
		t.Fatalf("%+v", last)
	}
	if len(h.NeedsYou(time.Now())) != 0 {
		t.Fatal("answered question still needs the owner")
	}
	if _, _, err := h.AskOwner("a", hub.AskInput{Text: "x", Options: []string{"only one"}}); code(err) != "invalid" {
		t.Fatal(err)
	}
}

func TestApprovalsExpireAndAreDecidedOnce(t *testing.T) {
	h := newHub(t)
	add(t, h, "a")
	a, _, _ := h.RequestApproval("a", hub.ApprovalInput{Action: "send email to client", TTLMinutes: 5})
	if len(h.NeedsYou(time.Now())) != 1 {
		t.Fatal("approval missing")
	}
	later := time.Now().Add(6 * time.Minute)
	if len(h.NeedsYou(later)) != 0 {
		t.Fatal("expired approvals must leave the list")
	}
	if c := code2(h.DecideApproval(a.ID, "approve", later)); c != "expired" {
		t.Fatal(c)
	}
	if _, err := h.DecideApproval(a.ID, "deny", time.Now()); err != nil {
		t.Fatal(err)
	}
	if c := code2(h.DecideApproval(a.ID, "approve", time.Now())); c != "conflict" {
		t.Fatal(c)
	}
	items := h.Inbox("a", 0, 100)
	if items[len(items)-1].Text != "deny" {
		t.Fatal(items)
	}
}

func TestIdempotencyKeyReplaysTheFirstWrite(t *testing.T) {
	h := newHub(t)
	add(t, h, "a")
	first, replayed, _ := h.PostNotice("a", hub.NoticeInput{Title: "New invoice", IdempotencyKey: "inv-42"})
	if replayed {
		t.Fatal("first write is not a replay")
	}
	again, replayed, _ := h.PostNotice("a", hub.NoticeInput{Title: "New invoice (retry)", IdempotencyKey: "inv-42"})
	if !replayed || again.ID != first.ID || len(h.Snapshot(time.Now()).Notices) != 1 {
		t.Fatalf("%+v %v", again, replayed)
	}
	add(t, h, "b")
	if _, replayed, _ := h.PostNotice("b", hub.NoticeInput{Title: "x", IdempotencyKey: "inv-42"}); replayed {
		t.Fatal("keys are per resident")
	}
}

func TestTokensRotateAndRevoke(t *testing.T) {
	h := newHub(t)
	token := add(t, h, "a")
	if r, ok := h.Authenticate(token); !ok || r.ID != "a" {
		t.Fatal("token must authenticate")
	}
	if _, ok := h.Authenticate("rr_wrong"); ok {
		t.Fatal("wrong token authenticated")
	}
	next, _ := h.RotateToken("a")
	if _, ok := h.Authenticate(token); ok {
		t.Fatal("old token still works after rotation")
	}
	if _, ok := h.Authenticate(next); !ok {
		t.Fatal("new token does not work")
	}
	_ = h.RemoveResident("a")
	if _, ok := h.Authenticate(next); ok {
		t.Fatal("removed resident still authenticates")
	}
	if c := code2(h.Dispatch(hub.DispatchInput{To: "a", Title: "x"})); c != "not_found" {
		t.Fatal(c)
	}
}

func TestValidation(t *testing.T) {
	h := newHub(t)
	cases := map[string]error{
		"empty name":   second(h.AddResident(hub.ResidentInput{Name: ""})),
		"unknown wake": second(h.AddResident(hub.ResidentInput{Name: "x", Wake: &hub.Wake{Type: "pigeon"}})),
		"ftp webhook":  second(h.AddResident(hub.ResidentInput{Name: "x", Wake: &hub.Wake{Type: "webhook", URL: "ftp://x"}})),
	}
	for name, err := range cases {
		if code(err) != "invalid" {
			t.Errorf("%s: %v", name, err)
		}
	}
	add(t, h, "x")
	if err := second(h.AddResident(hub.ResidentInput{Name: "x"})); code(err) != "conflict" {
		t.Fatal(err)
	}
	long := make([]byte, 201)
	for i := range long {
		long[i] = 'a'
	}
	if c := code2(h.Dispatch(hub.DispatchInput{To: "x", Title: string(long)})); c != "invalid" {
		t.Fatal(c)
	}
	if c := code2(h.Dispatch(hub.DispatchInput{To: "x", Title: "ok", ParentID: "T-99"})); c != "not_found" {
		t.Fatal(c)
	}
}

func second(_ hub.Resident, _ string, err error) error { return err }

func TestStateSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ravens.db")
	st, _ := store.Open(context.Background(), path)
	h, _ := hub.New(context.Background(), st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, token, _ := h.AddResident(hub.ResidentInput{Name: "a"})
	_, _ = h.Dispatch(hub.DispatchInput{To: "a", Title: "one"})
	q, _, _ := h.AskOwner("a", hub.AskInput{Text: "ok?"})
	_ = st.Close()

	again := open(t, path)
	if r, ok := again.Authenticate(token); !ok || r.ID != "a" {
		t.Fatal("token lost on restart")
	}
	if task, _ := again.Task("T-1"); task.Title != "one" {
		t.Fatal(task)
	}
	if got, ok := again.Question(q.ID); !ok || got.Text != "ok?" {
		t.Fatal(got)
	}
	if task, _ := again.Dispatch(hub.DispatchInput{To: "a", Title: "two"}); task.ID != "T-2" {
		t.Fatalf("ids must keep counting: %s", task.ID)
	}
}

func TestNeedsYouKeepsLogOrderWithinTheSameMillisecond(t *testing.T) {
	h := newHub(t)
	add(t, h, "a")
	_, _, _ = h.AskOwner("a", hub.AskInput{Text: "q"})
	_, _, _ = h.RequestApproval("a", hub.ApprovalInput{Action: "a"})
	_, _, _ = h.PostNotice("a", hub.NoticeInput{Title: "n"})
	var kinds []string
	for _, n := range h.NeedsYou(time.Now()) {
		kinds = append(kinds, n.Kind)
	}
	if len(kinds) != 3 || kinds[0] != "question" || kinds[1] != "approval" || kinds[2] != "notice" {
		t.Fatal(kinds)
	}
}

func TestIdempotencyKeysArePerOperationAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ravens.db")
	h := open(t, path)
	add(t, h, "a")
	for pass := 0; pass < 2; pass++ {
		q, qr, qe := h.AskOwner("a", hub.AskInput{Text: "question", IdempotencyKey: "same"})
		a, ar, ae := h.RequestApproval("a", hub.ApprovalInput{Action: "action", IdempotencyKey: "same"})
		n, nr, ne := h.PostNotice("a", hub.NoticeInput{Title: "notice", IdempotencyKey: "same"})
		m, mr, me := h.MessageOwner("a", hub.MessageInput{Text: "message", IdempotencyKey: "same"})
		if qe != nil || ae != nil || ne != nil || me != nil {
			t.Fatalf("errors: %v %v %v %v", qe, ae, ne, me)
		}
		if q.ID != "Q-1" || a.ID != "A-1" || n.ID != "N-1" || m.ID != "M-1" {
			t.Fatalf("IDs: %s %s %s %s", q.ID, a.ID, n.ID, m.ID)
		}
		want := pass > 0
		if qr != want || ar != want || nr != want || mr != want {
			t.Fatalf("replayed: %v %v %v %v", qr, ar, nr, mr)
		}
		h = open(t, path)
	}
}

func TestQuestionAndApprovalTaskAccessMatchesTaskFor(t *testing.T) {
	h := newHub(t)
	add(t, h, "alice")
	add(t, h, "bob")
	task, err := h.Dispatch(hub.DispatchInput{To: "alice", Title: "private"})
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"alice", "bob", hub.Owner} {
		for _, id := range []string{task.ID, "T-99", ""} {
			want := "ok"
			if id != "" {
				want = code2(h.TaskFor(actor, id))
			}
			_, _, err := h.AskOwner(actor, hub.AskInput{Text: "question", TaskID: id})
			if code(err) != want {
				t.Errorf("question actor=%s task=%s: %v, want %s", actor, id, err, want)
			}
			_, _, err = h.RequestApproval(actor, hub.ApprovalInput{Action: "action", TaskID: id})
			if code(err) != want {
				t.Errorf("approval actor=%s task=%s: %v, want %s", actor, id, err, want)
			}
		}
	}
}

func TestListenerHidesUnreadableTaskReferences(t *testing.T) {
	h := newHub(t)
	add(t, h, "alice")
	add(t, h, "bob")
	task, err := h.Dispatch(hub.DispatchInput{To: "alice", Title: "private"})
	if err != nil {
		t.Fatal(err)
	}
	var item *hub.Item
	h.On(func(n hub.Note) {
		if n.Recipient == "bob" {
			item = n.Item
		}
	})
	if _, err := h.MessageResident("bob", "hello", task.ID); err != nil {
		t.Fatal(err)
	}
	if item == nil || item.Task != nil || item.TaskID != "" {
		t.Fatalf("listener item: %+v", item)
	}
}
