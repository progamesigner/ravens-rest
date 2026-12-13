// Package hub validates commands from the owner and from residents, appends them to the
// event log and keeps the projection current. Everything else reads state through it.
package hub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/progamesigner/ravens-rest/internal/store"
	"github.com/progamesigner/ravens-rest/internal/webhooks"
)

// Error is a refused command. Code is one of invalid, not_found, conflict, forbidden, expired.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func fail(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Note is what listeners get for each event: the event, and whose inbox it lands in.
type Note struct {
	Event     Ev
	Recipient string
	Item      *Item // the inbox item, when Recipient is set
}

type Hub struct {
	store     *store.Store
	log       *slog.Logger
	mu        sync.RWMutex
	state     *State
	byToken   map[string]string // token hash -> resident id
	listeners []func(Note)
	changed   chan struct{} // closed and replaced on every change
}

// New replays the log into memory.
func New(ctx context.Context, st *store.Store, log *slog.Logger) (*Hub, error) {
	h := &Hub{store: st, log: log, state: newState(), byToken: map[string]string{}, changed: make(chan struct{})}
	events, err := st.Since(ctx, 0)
	if err != nil {
		return nil, err
	}
	for _, raw := range events {
		e, err := decode(raw)
		if err != nil {
			return nil, fmt.Errorf("event %d: %w", raw.Seq, err)
		}
		h.applyLocked(e)
	}
	return h, nil
}

// On registers a listener. Listeners run in order after the change is visible; keep them quick.
func (h *Hub) On(fn func(Note)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listeners = append(h.listeners, fn)
}

// Changed returns a channel closed at the next change. Poke closes it without an event.
func (h *Hub) Changed() <-chan struct{} {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.changed
}

func (h *Hub) Poke() {
	h.mu.Lock()
	close(h.changed)
	h.changed = make(chan struct{})
	h.mu.Unlock()
}

func (h *Hub) applyLocked(e Ev) string {
	to := h.state.apply(e)
	switch e.Type {
	case "resident.added", "resident.updated":
		if e.D.TokenHash != "" {
			h.dropTokens(e.D.ID)
			h.byToken[e.D.TokenHash] = e.D.ID
		}
	case "resident.removed":
		h.dropTokens(e.D.ID)
	}
	return to
}

func (h *Hub) dropTokens(id string) {
	for k, v := range h.byToken {
		if v == id {
			delete(h.byToken, k)
		}
	}
}

// emitLocked appends and applies; the caller holds the lock and must call the returned func after unlocking.
func (h *Hub) emitLocked(typ, actor string, d Data) (func(), error) {
	raw, err := h.store.Append(context.Background(), typ, actor, d)
	if err != nil {
		return nil, err
	}
	e := Ev{Seq: raw.Seq, At: raw.At, Type: typ, Actor: actor, D: d}
	to := h.applyLocked(e)
	n := Note{Event: e, Recipient: to}
	if to != "" {
		it := h.state.item(e, to)
		n.Item = &it
	}
	close(h.changed)
	h.changed = make(chan struct{})
	listeners := slices.Clone(h.listeners)
	return func() {
		for _, fn := range listeners {
			fn(n)
		}
	}, nil
}

// do runs a command under the lock and notifies listeners after it returns.
func (h *Hub) do(fn func(emit func(typ, actor string, d Data) error) error) error {
	var after []func()
	err := func() error {
		h.mu.Lock()
		defer h.mu.Unlock()
		return fn(func(typ, actor string, d Data) error {
			notify, err := h.emitLocked(typ, actor, d)
			if err == nil {
				after = append(after, notify)
			}
			return err
		})
	}()
	for _, f := range after {
		f()
	}
	return err
}

func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken(prefix string) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func text(v, field string, max int, required bool) (string, error) {
	if v == "" {
		if required {
			return "", fail("invalid", "%s is required", field)
		}
		return "", nil
	}
	if utf8.RuneCountInString(v) > max {
		return "", fail("invalid", "%s is longer than %d characters", field, max)
	}
	return v, nil
}

func optText(v *string, field string, max int) (*string, error) {
	if v == nil {
		return nil, nil
	}
	s, err := text(*v, field, max, false)
	if err != nil || s == "" {
		return nil, err
	}
	return &s, nil
}

var wakeTypes = []string{"none", "webhook", "claude_routine", "mcp_events", "hc", "command"}

func ValidateWake(w *Wake) (Wake, error) {
	if w == nil {
		return Wake{Type: "none"}, nil
	}
	if !slices.Contains(wakeTypes, w.Type) {
		return Wake{}, fail("invalid", "wake.type must be one of %s", strings.Join(wakeTypes, ", "))
	}
	switch w.Type {
	case "webhook":
		u, err := url.Parse(w.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return Wake{}, fail("invalid", "wake.url must be an http(s) URL with a host")
		}
		if w.Secret != "" {
			if _, err := webhooks.Key(w.Secret); err != nil {
				return Wake{}, fail("invalid", "wake.secret: %s", err)
			}
		}
	case "claude_routine":
		if w.RoutineID == "" || w.Token == "" {
			return Wake{}, fail("invalid", "wake.routineId and wake.token are required")
		}
	case "hc":
		if w.Terminal == "" {
			return Wake{}, fail("invalid", "wake.terminal is required")
		}
	case "command":
		if len(w.Argv) == 0 {
			return Wake{}, fail("invalid", "wake.argv is required")
		}
	}
	return *w, nil
}

// ---- reads ----

func (h *Hub) Seq() int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.state.Seq
}

// Authenticate maps a resident token to its active resident.
func (h *Hub) Authenticate(token string) (Resident, bool) {
	if token == "" {
		return Resident{}, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	r := h.state.Residents[h.byToken[hash(token)]]
	if r == nil || !r.Active {
		return Resident{}, false
	}
	return *r, true
}

func (h *Hub) residentLocked(id string) (*Resident, error) {
	r := h.state.Residents[id]
	if r == nil || !r.Active {
		return nil, fail("not_found", "no resident %s", id)
	}
	return r, nil
}

func (h *Hub) taskLocked(id string) (*Task, error) {
	t := h.state.Tasks[id]
	if t == nil {
		return nil, fail("not_found", "no task %s", id)
	}
	return t, nil
}

func (h *Hub) Resident(id string) (Resident, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, err := h.residentLocked(id)
	if err != nil {
		return Resident{}, err
	}
	return *r, nil
}

// WithLiveResident guards external writes against removal or ID reuse; fn must not call the hub.
func (h *Hub) WithLiveResident(resident Resident, fn func() error) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if err := h.liveResidentLocked(resident); err != nil {
		return err
	}
	return fn()
}

func (h *Hub) liveResidentLocked(resident Resident) error {
	r, err := h.residentLocked(resident.ID)
	if err != nil {
		return err
	}
	if r.generation != resident.generation {
		return fail("not_found", "resident %s was replaced", resident.ID)
	}
	return nil
}

// Trusted callers omit authenticated; MCP supplies the resident captured at authentication.
func (h *Hub) checkAuthenticatedLocked(actor string, authenticated []Resident) error {
	for _, resident := range authenticated {
		if resident.ID != actor {
			return fail("forbidden", "resident does not match actor")
		}
		if err := h.liveResidentLocked(resident); err != nil {
			return err
		}
	}
	return nil
}

func (h *Hub) Residents() []Resident {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []Resident
	for _, r := range h.state.Residents {
		if r.Active {
			out = append(out, *r)
		}
	}
	slices.SortFunc(out, func(a, b Resident) int { return a.JoinedAt.Compare(b.JoinedAt) })
	return out
}

func (h *Hub) Task(id string) (Task, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	t, err := h.taskLocked(id)
	if err != nil {
		return Task{}, err
	}
	return *t, nil
}

// TaskFor returns a task the resident gave or was given.
func (h *Hub) TaskFor(resident, id string, authenticated ...Resident) (Task, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if err := h.checkAuthenticatedLocked(resident, authenticated); err != nil {
		return Task{}, err
	}
	t, err := h.taskLocked(id)
	if err != nil || !t.readableBy(resident) {
		return Task{}, fail("not_found", "no task %s for you", id)
	}
	return *t, nil
}

func (h *Hub) OpenTasks(resident string) []Task {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.openTasksLocked(resident)
}

func (h *Hub) openTasksLocked(resident string) []Task {
	var out []Task
	for _, t := range h.state.Tasks {
		if t.To == resident && !Final(t.Status) {
			out = append(out, *t)
		}
	}
	slices.SortFunc(out, func(a, b Task) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

func (h *Hub) Inbox(resident string, after int64, limit int) []Item {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.state.inbox(resident, after, limit)
}

// InboxFor reads a resident's inbox and unread count from the same authenticated snapshot.
func (h *Hub) InboxFor(resident Resident, after int64, limit int) ([]Item, int, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if err := h.liveResidentLocked(resident); err != nil {
		return nil, 0, err
	}
	return h.state.inbox(resident.ID, after, limit), h.state.unacked(resident.ID), nil
}

func (h *Hub) StatusFor(resident Resident) ([]Task, int, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if err := h.liveResidentLocked(resident); err != nil {
		return nil, 0, err
	}
	return h.openTasksLocked(resident.ID), h.state.unacked(resident.ID), nil
}

func (h *Hub) Unacked(resident string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.state.unacked(resident)
}

func (h *Hub) NeedsYou(now time.Time) []Need {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.state.needsYou(now)
}

func (h *Hub) Question(id string) (Question, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	q := h.state.Questions[id]
	if q == nil {
		return Question{}, false
	}
	return *q, true
}

// Snapshot is everything the owner's view shows.
type Snapshot struct {
	Seq           int64             `json:"seq"`
	ResidentNames map[string]string `json:"residentNames"`
	Residents     []Resident        `json:"residents"`
	NeedsYou      []Need            `json:"needsYou"`
	Tasks         []Task            `json:"tasks"`
	Questions     []Question        `json:"questions"`
	Approvals     []Approval        `json:"approvals"`
	Notices       []Notice          `json:"notices"`
	Messages      []Message         `json:"messages"`
}

func (h *Hub) Snapshot(now time.Time) Snapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s := h.state
	names := make(map[string]string, len(s.Residents))
	for id, r := range s.Residents {
		names[id] = r.Name
	}
	return Snapshot{
		ResidentNames: names,
		Seq:           s.Seq,
		NeedsYou:      s.needsYou(now),
		Tasks:         recent(s.Tasks, func(t *Task) time.Time { return t.UpdatedAt }, 200),
		Questions:     recent(s.Questions, func(q *Question) time.Time { return q.AskedAt }, 50),
		Approvals:     recent(s.Approvals, func(a *Approval) time.Time { return a.RequestedAt }, 50),
		Notices:       recent(s.Notices, func(n *Notice) time.Time { return n.PostedAt }, 50),
		Messages:      recent(s.Messages, func(m *Message) time.Time { return m.At }, 100),
	}
}

// ---- owner commands ----

type ResidentInput struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Wake *Wake  `json:"wake"`
}

// AddResident returns the resident and its token, which is shown only this once.
func (h *Hub) AddResident(in ResidentInput) (Resident, string, error) {
	var out Resident
	token := newToken("rr_")
	err := h.do(func(emit func(string, string, Data) error) error {
		name, err := text(in.Name, "name", 60, true)
		if err != nil {
			return err
		}
		if in.ID != "" {
			return fail("invalid", "resident ids are generated")
		}
		id := uuid.NewString()
		for h.state.Residents[id] != nil {
			id = uuid.NewString()
		}
		wake, err := ValidateWake(in.Wake)
		if err != nil {
			return err
		}
		kind, err := text(in.Kind, "kind", 40, false)
		if err != nil {
			return err
		}
		if kind == "" {
			kind = "generic"
		}
		if err := emit("resident.added", Owner, Data{ID: id, Name: name, Kind: kind, Wake: &wake, TokenHash: hash(token)}); err != nil {
			return err
		}
		out = *h.state.Residents[id]
		return nil
	})
	return out, token, err
}

type ResidentPatch struct {
	Name *string `json:"name"`
	Wake *Wake   `json:"wake"`
}

func (h *Hub) UpdateResident(id string, p ResidentPatch) (Resident, error) {
	var out Resident
	err := h.do(func(emit func(string, string, Data) error) error {
		if _, err := h.residentLocked(id); err != nil {
			return err
		}
		d := Data{ID: id}
		if p.Name != nil {
			name, err := text(*p.Name, "name", 60, true)
			if err != nil {
				return err
			}
			d.Name = name
		}
		if p.Wake != nil {
			w, err := ValidateWake(p.Wake)
			if err != nil {
				return err
			}
			d.Wake = &w
		}
		if err := emit("resident.updated", Owner, d); err != nil {
			return err
		}
		out = *h.state.Residents[id]
		return nil
	})
	return out, err
}

func (h *Hub) RotateToken(id string) (string, error) {
	token := newToken("rr_")
	err := h.do(func(emit func(string, string, Data) error) error {
		if _, err := h.residentLocked(id); err != nil {
			return err
		}
		return emit("resident.updated", Owner, Data{ID: id, TokenHash: hash(token)})
	})
	return token, err
}

func (h *Hub) RemoveResident(id string) error {
	return h.removeResident(id, nil)
}

// RemoveLiveResident removes only the generation captured in resident.
func (h *Hub) RemoveLiveResident(resident Resident) error {
	return h.removeResident(resident.ID, &resident)
}

func (h *Hub) removeResident(id string, resident *Resident) error {
	return h.do(func(emit func(string, string, Data) error) error {
		r, err := h.residentLocked(id)
		if err != nil {
			return err
		}
		if resident != nil && r.generation != resident.generation {
			return fail("not_found", "resident %s was replaced", id)
		}
		if err := h.store.RevokeResident(context.Background(), id); err != nil {
			return err
		}
		return emit("resident.removed", Owner, Data{ID: id})
	})
}

type DispatchInput struct {
	To       string `json:"to"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	ParentID string `json:"parentId"`
}

func (h *Hub) Dispatch(in DispatchInput) (Task, error) {
	var out Task
	err := h.do(func(emit func(string, string, Data) error) error {
		if _, err := h.residentLocked(in.To); err != nil {
			return err
		}
		if in.ParentID != "" {
			if _, err := h.taskLocked(in.ParentID); err != nil {
				return err
			}
		}
		title, err := text(in.Title, "title", 200, true)
		if err != nil {
			return err
		}
		body, err := text(in.Body, "body", 20000, false)
		if err != nil {
			return err
		}
		id := h.state.nextID("T")
		if err := emit("task.created", Owner, Data{ID: id, To: in.To, Title: title, Body: body, ParentID: in.ParentID}); err != nil {
			return err
		}
		out = *h.state.Tasks[id]
		return nil
	})
	return out, err
}

func (h *Hub) MessageResident(to, body, taskID string) (Message, error) {
	var out Message
	err := h.do(func(emit func(string, string, Data) error) error {
		if _, err := h.residentLocked(to); err != nil {
			return err
		}
		if taskID != "" {
			if _, err := h.taskLocked(taskID); err != nil {
				return err
			}
		}
		t, err := text(body, "text", 20000, true)
		if err != nil {
			return err
		}
		id := h.state.nextID("M")
		if err := emit("message.sent", Owner, Data{ID: id, To: to, Text: t, TaskID: taskID}); err != nil {
			return err
		}
		out = *h.state.Messages[id]
		return nil
	})
	return out, err
}

func (h *Hub) AnswerQuestion(id, answer string) (Question, error) {
	var out Question
	err := h.do(func(emit func(string, string, Data) error) error {
		q := h.state.Questions[id]
		if q == nil {
			return fail("not_found", "no question %s", id)
		}
		if q.Answer != nil {
			return fail("conflict", "question %s was already answered", id)
		}
		a, err := text(answer, "answer", 20000, true)
		if err != nil {
			return err
		}
		if len(q.Options) > 0 && !slices.Contains(q.Options, a) {
			return fail("invalid", "answer must be one of: %s", strings.Join(q.Options, " | "))
		}
		if err := emit("question.answered", Owner, Data{ID: id, Answer: a}); err != nil {
			return err
		}
		out = *q
		return nil
	})
	return out, err
}

func (h *Hub) DecideApproval(id, decision string, now time.Time) (Approval, error) {
	var out Approval
	err := h.do(func(emit func(string, string, Data) error) error {
		a := h.state.Approvals[id]
		if a == nil {
			return fail("not_found", "no approval %s", id)
		}
		if a.Decision != "" {
			return fail("conflict", "approval %s was already decided", id)
		}
		if !a.ExpiresAt.After(now) {
			return fail("expired", "approval %s expired", id)
		}
		if decision != "approve" && decision != "deny" {
			return fail("invalid", "decision must be approve or deny")
		}
		if err := emit("approval.decided", Owner, Data{ID: id, Decision: decision}); err != nil {
			return err
		}
		out = *a
		return nil
	})
	return out, err
}

// OwnerSetTask reopens a finished task (queued), accepts (completed) an open one, or cancels an
// open or failed one.
func (h *Hub) OwnerSetTask(id, status, note string) (Task, error) {
	var out Task
	err := h.do(func(emit func(string, string, Data) error) error {
		t, err := h.taskLocked(id)
		if err != nil {
			return err
		}
		switch status {
		case "queued":
			if !Final(t.Status) {
				return fail("conflict", "task %s is still open", id)
			}
		case "completed", "cancelled":
			if Final(t.Status) && !(status == "cancelled" && t.Status == "failed") {
				return fail("conflict", "task %s is already %s", id, t.Status)
			}
		default:
			return fail("invalid", "owner can set queued (reopen), completed (accept) or cancelled")
		}
		n, err := text(note, "note", 2000, false)
		if err != nil {
			return err
		}
		d := Data{ID: id, Status: status}
		if n != "" {
			d.Note = &n
		}
		if err := emit("task.status", Owner, d); err != nil {
			return err
		}
		out = *t
		return nil
	})
	return out, err
}

func (h *Hub) DismissNotice(id string) error {
	return h.do(func(emit func(string, string, Data) error) error {
		n := h.state.Notices[id]
		if n == nil {
			return fail("not_found", "no notice %s", id)
		}
		if n.Dismissed {
			return nil
		}
		return emit("notice.dismissed", Owner, Data{ID: id})
	})
}

// ---- resident commands; actor is the authenticated resident ----

// Ack marks inbox items received and returns how many were new.
func (h *Hub) Ack(actor string, seqs []int64, authenticated ...Resident) (int, error) {
	var n int
	err := h.do(func(emit func(string, string, Data) error) error {
		if err := h.checkAuthenticatedLocked(actor, authenticated); err != nil {
			return err
		}
		mine := map[int64]bool{}
		for _, i := range h.state.inboxes[actor] {
			mine[h.state.events[i].Seq] = true
		}
		var valid []int64
		for _, s := range seqs {
			if mine[s] && !h.state.acked[actor][s] && !slices.Contains(valid, s) {
				valid = append(valid, s)
			}
		}
		n = len(valid)
		if n == 0 {
			return nil
		}
		return emit("inbox.acked", actor, Data{Seqs: valid})
	})
	return n, err
}

type TaskUpdate struct {
	TaskID string  `json:"taskId"`
	Status string  `json:"status"`
	Note   *string `json:"note"`
	Result *string `json:"result"`
}

func (h *Hub) UpdateTask(actor string, in TaskUpdate, authenticated ...Resident) (Task, error) {
	var out Task
	err := h.do(func(emit func(string, string, Data) error) error {
		if err := h.checkAuthenticatedLocked(actor, authenticated); err != nil {
			return err
		}
		t, err := h.taskLocked(in.TaskID)
		if err != nil {
			return err
		}
		if t.To != actor {
			return fail("forbidden", "task %s is not yours", t.ID)
		}
		if in.Status == "queued" || !slices.Contains(TaskStatuses, in.Status) {
			return fail("invalid", "status must be received, running, waiting, completed, failed or cancelled")
		}
		if Final(t.Status) {
			return fail("conflict", "task %s is already %s", t.ID, t.Status)
		}
		note, err := optText(in.Note, "note", 2000)
		if err != nil {
			return err
		}
		result, err := optText(in.Result, "result", 50000)
		if err != nil {
			return err
		}
		if err := emit("task.status", actor, Data{ID: t.ID, Status: in.Status, Note: note, Result: result}); err != nil {
			return err
		}
		out = *t
		return nil
	})
	return out, err
}

// once replays a retried write: the same idempotency key returns the first result.
func (h *Hub) onceLocked(actor, operation, key string) (string, bool) {
	if key == "" {
		return "", false
	}
	id, ok := h.state.idem[actor+"\x00"+operation+"\x00"+key]
	return id, ok
}

func (h *Hub) checkTaskLocked(id string) error {
	if id == "" {
		return nil
	}
	_, err := h.taskLocked(id)
	return err
}

func (h *Hub) checkTaskAccessLocked(actor, id string) error {
	if id == "" {
		return nil
	}
	t, err := h.taskLocked(id)
	if err != nil || !t.readableBy(actor) {
		return fail("not_found", "no task %s for you", id)
	}
	return nil
}

type AskInput struct {
	Text           string   `json:"text"`
	Options        []string `json:"options"`
	TaskID         string   `json:"taskId"`
	IdempotencyKey string   `json:"idempotencyKey"`
}

func (h *Hub) AskOwner(actor string, in AskInput, authenticated ...Resident) (Question, bool, error) {
	var out Question
	var replayed bool
	err := h.do(func(emit func(string, string, Data) error) error {
		if err := h.checkAuthenticatedLocked(actor, authenticated); err != nil {
			return err
		}
		if id, ok := h.onceLocked(actor, "question.asked", in.IdempotencyKey); ok {
			out, replayed = *h.state.Questions[id], true
			return nil
		}
		if err := h.checkTaskAccessLocked(actor, in.TaskID); err != nil {
			return err
		}
		if in.Options != nil && (len(in.Options) < 2 || len(in.Options) > 8) {
			return fail("invalid", "options needs 2 to 8 entries")
		}
		for i, o := range in.Options {
			if _, err := text(o, fmt.Sprintf("options[%d]", i), 200, true); err != nil {
				return err
			}
		}
		t, err := text(in.Text, "text", 4000, true)
		if err != nil {
			return err
		}
		id := h.state.nextID("Q")
		if err := emit("question.asked", actor, Data{ID: id, Text: t, Options: in.Options, TaskID: in.TaskID, Idem: in.IdempotencyKey}); err != nil {
			return err
		}
		out = *h.state.Questions[id]
		return nil
	})
	return out, replayed, err
}

type ApprovalInput struct {
	Action         string `json:"action"`
	Detail         string `json:"detail"`
	TaskID         string `json:"taskId"`
	TTLMinutes     int    `json:"ttlMinutes"`
	IdempotencyKey string `json:"idempotencyKey"`
}

func (h *Hub) RequestApproval(actor string, in ApprovalInput, authenticated ...Resident) (Approval, bool, error) {
	var out Approval
	var replayed bool
	err := h.do(func(emit func(string, string, Data) error) error {
		if err := h.checkAuthenticatedLocked(actor, authenticated); err != nil {
			return err
		}
		if id, ok := h.onceLocked(actor, "approval.requested", in.IdempotencyKey); ok {
			out, replayed = *h.state.Approvals[id], true
			return nil
		}
		if err := h.checkTaskAccessLocked(actor, in.TaskID); err != nil {
			return err
		}
		ttl := in.TTLMinutes
		if ttl == 0 {
			ttl = 24 * 60
		}
		ttl = min(max(ttl, 5), 7*24*60)
		action, err := text(in.Action, "action", 300, true)
		if err != nil {
			return err
		}
		detail, err := text(in.Detail, "detail", 4000, false)
		if err != nil {
			return err
		}
		id := h.state.nextID("A")
		exp := time.Now().UTC().Add(time.Duration(ttl) * time.Minute).Truncate(time.Millisecond)
		if err := emit("approval.requested", actor, Data{ID: id, Action: action, Detail: detail, TaskID: in.TaskID, ExpiresAt: &exp, Idem: in.IdempotencyKey}); err != nil {
			return err
		}
		out = *h.state.Approvals[id]
		return nil
	})
	return out, replayed, err
}

type NoticeInput struct {
	Title          string `json:"title"`
	Body           string `json:"body"`
	URL            string `json:"url"`
	IdempotencyKey string `json:"idempotencyKey"`
}

func (h *Hub) PostNotice(actor string, in NoticeInput, authenticated ...Resident) (Notice, bool, error) {
	var out Notice
	var replayed bool
	err := h.do(func(emit func(string, string, Data) error) error {
		if err := h.checkAuthenticatedLocked(actor, authenticated); err != nil {
			return err
		}
		if id, ok := h.onceLocked(actor, "notice.posted", in.IdempotencyKey); ok {
			out, replayed = *h.state.Notices[id], true
			return nil
		}
		if in.URL != "" && !strings.HasPrefix(in.URL, "https://") && !strings.HasPrefix(in.URL, "http://") {
			return fail("invalid", "url must be http(s)")
		}
		title, err := text(in.Title, "title", 200, true)
		if err != nil {
			return err
		}
		body, err := text(in.Body, "body", 20000, false)
		if err != nil {
			return err
		}
		id := h.state.nextID("N")
		if err := emit("notice.posted", actor, Data{ID: id, Title: title, Body: body, URL: in.URL, Idem: in.IdempotencyKey}); err != nil {
			return err
		}
		out = *h.state.Notices[id]
		return nil
	})
	return out, replayed, err
}

type MessageInput struct {
	Text           string `json:"text"`
	TaskID         string `json:"taskId"`
	IdempotencyKey string `json:"idempotencyKey"`
}

func (h *Hub) MessageOwner(actor string, in MessageInput, authenticated ...Resident) (Message, bool, error) {
	var out Message
	var replayed bool
	err := h.do(func(emit func(string, string, Data) error) error {
		if err := h.checkAuthenticatedLocked(actor, authenticated); err != nil {
			return err
		}
		if id, ok := h.onceLocked(actor, "message.sent", in.IdempotencyKey); ok {
			out, replayed = *h.state.Messages[id], true
			return nil
		}
		if err := h.checkTaskLocked(in.TaskID); err != nil {
			return err
		}
		t, err := text(in.Text, "text", 20000, true)
		if err != nil {
			return err
		}
		id := h.state.nextID("M")
		if err := emit("message.sent", actor, Data{ID: id, To: Owner, Text: t, TaskID: in.TaskID, Idem: in.IdempotencyKey}); err != nil {
			return err
		}
		out = *h.state.Messages[id]
		return nil
	})
	return out, replayed, err
}

// RecordWake logs a wake attempt so the owner can see whether residents are reachable.
func (h *Hub) RecordWake(resident, adapter string, ok bool, detail string, authenticated ...Resident) {
	if len(detail) > 300 {
		detail = detail[:300]
	}
	err := h.do(func(emit func(string, string, Data) error) error {
		if err := h.checkAuthenticatedLocked(resident, authenticated); err != nil {
			return err
		}
		return emit("wake.attempted", "system", Data{Resident: resident, Adapter: adapter, OK: ok, Detail: detail})
	})
	if err != nil {
		h.log.Error("record wake", "err", err)
	}
}

// IsCode reports whether err is a hub.Error with that code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
