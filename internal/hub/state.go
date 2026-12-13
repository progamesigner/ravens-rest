package hub

import (
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/progamesigner/ravens-rest/internal/store"
)

const Owner = "owner"

var TaskStatuses = []string{"queued", "received", "running", "waiting", "completed", "failed", "cancelled"}

func Final(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

// Wake says how to nudge a resident that cannot listen on its own.
type Wake struct {
	Type      string   `json:"type"`
	URL       string   `json:"url,omitempty"`
	Bearer    string   `json:"bearer,omitempty"`
	Secret    string   `json:"secret,omitempty"`
	RoutineID string   `json:"routineId,omitempty"`
	Token     string   `json:"token,omitempty"`
	Terminal  string   `json:"terminal,omitempty"`
	Argv      []string `json:"argv,omitempty"`
}

type WakeResult struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail"`
}

type Resident struct {
	generation int64
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Kind       string      `json:"kind"`
	Wake       Wake        `json:"wake"`
	TokenHash  string      `json:"-"`
	Active     bool        `json:"active"`
	JoinedAt   time.Time   `json:"joinedAt"`
	LastSeenAt *time.Time  `json:"lastSeenAt,omitempty"`
	LastWake   *WakeResult `json:"lastWake,omitempty"`
}

type Task struct {
	ID        string    `json:"id"`
	To        string    `json:"to"`
	From      string    `json:"from"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Note      *string   `json:"note,omitempty"`
	Result    *string   `json:"result,omitempty"`
	ParentID  string    `json:"parentId,omitempty"`
}

func (t *Task) readableBy(resident string) bool {
	return t != nil && (t.To == resident || t.From == resident)
}

type Question struct {
	ID         string     `json:"id"`
	From       string     `json:"from"`
	TaskID     string     `json:"taskId,omitempty"`
	Text       string     `json:"text"`
	Options    []string   `json:"options,omitempty"`
	AskedAt    time.Time  `json:"askedAt"`
	Answer     *string    `json:"answer,omitempty"`
	AnsweredAt *time.Time `json:"answeredAt,omitempty"`
}

type Approval struct {
	ID          string     `json:"id"`
	From        string     `json:"from"`
	TaskID      string     `json:"taskId,omitempty"`
	Action      string     `json:"action"`
	Detail      string     `json:"detail"`
	RequestedAt time.Time  `json:"requestedAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	Decision    string     `json:"decision,omitempty"`
	DecidedAt   *time.Time `json:"decidedAt,omitempty"`
}

type Notice struct {
	ID        string    `json:"id"`
	From      string    `json:"from"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	URL       string    `json:"url,omitempty"`
	PostedAt  time.Time `json:"postedAt"`
	Dismissed bool      `json:"dismissed"`
}

type Message struct {
	ID     string    `json:"id"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Text   string    `json:"text"`
	TaskID string    `json:"taskId,omitempty"`
	At     time.Time `json:"at"`
}

// Data is the payload of every event type; each type sets the fields it needs.
type Data struct {
	ID        string     `json:"id,omitempty"`
	Name      string     `json:"name,omitempty"`
	Kind      string     `json:"kind,omitempty"`
	Wake      *Wake      `json:"wake,omitempty"`
	TokenHash string     `json:"tokenHash,omitempty"`
	To        string     `json:"to,omitempty"`
	Title     string     `json:"title,omitempty"`
	Body      string     `json:"body,omitempty"`
	ParentID  string     `json:"parentId,omitempty"`
	Status    string     `json:"status,omitempty"`
	Note      *string    `json:"note,omitempty"`
	Result    *string    `json:"result,omitempty"`
	Text      string     `json:"text,omitempty"`
	Options   []string   `json:"options,omitempty"`
	TaskID    string     `json:"taskId,omitempty"`
	Answer    string     `json:"answer,omitempty"`
	Action    string     `json:"action,omitempty"`
	Detail    string     `json:"detail,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Decision  string     `json:"decision,omitempty"`
	URL       string     `json:"url,omitempty"`
	Seqs      []int64    `json:"seqs,omitempty"`
	Resident  string     `json:"resident,omitempty"`
	Adapter   string     `json:"adapter,omitempty"`
	OK        bool       `json:"ok,omitempty"`
	Idem      string     `json:"idem,omitempty"`
}

// Ev is a decoded event.
type Ev struct {
	Seq   int64
	At    time.Time
	Type  string
	Actor string
	D     Data
}

func decode(e store.Event) (Ev, error) {
	var d Data
	err := json.Unmarshal(e.Data, &d)
	return Ev{Seq: e.Seq, At: e.At, Type: e.Type, Actor: e.Actor, D: d}, err
}

// State is the projection of the log. Hub guards it with its lock.
type State struct {
	Seq       int64
	Residents map[string]*Resident
	Tasks     map[string]*Task
	Questions map[string]*Question
	Approvals map[string]*Approval
	Notices   map[string]*Notice
	Messages  map[string]*Message
	acked     map[string]map[int64]bool
	idem      map[string]string // actor + "\x00" + operation + "\x00" + key -> entity id
	counters  map[string]int
	events    []Ev
	inboxes   map[string][]int // resident -> indexes into events, oldest first
	order     map[string]int64 // entity id -> seq of its last change, to order equal timestamps
}

func newState() *State {
	return &State{
		Residents: map[string]*Resident{}, Tasks: map[string]*Task{}, Questions: map[string]*Question{},
		Approvals: map[string]*Approval{}, Notices: map[string]*Notice{}, Messages: map[string]*Message{},
		acked: map[string]map[int64]bool{}, idem: map[string]string{}, counters: map[string]int{}, inboxes: map[string][]int{}, order: map[string]int64{},
	}
}

func (s *State) nextID(prefix string) string {
	return prefix + "-" + strconv.Itoa(s.counters[prefix]+1)
}

func (s *State) bump(id string) {
	prefix, n, ok := strings.Cut(id, "-")
	if !ok {
		return
	}
	if v, err := strconv.Atoi(n); err == nil && v > s.counters[prefix] {
		s.counters[prefix] = v
	}
}

// apply folds one event in and returns the resident it is news for, if any.
func (s *State) apply(e Ev) string {
	s.Seq = e.Seq
	d := e.D
	if d.Idem != "" {
		s.idem[e.Actor+"\x00"+e.Type+"\x00"+d.Idem] = d.ID
	}
	if d.ID != "" {
		s.order[d.ID] = e.Seq
	}
	if r := s.Residents[e.Actor]; r != nil {
		at := e.At
		r.LastSeenAt = &at
	}
	switch e.Type {
	case "resident.added":
		s.Residents[d.ID] = &Resident{generation: e.Seq, ID: d.ID, Name: d.Name, Kind: d.Kind, Wake: *d.Wake, TokenHash: d.TokenHash, Active: true, JoinedAt: e.At}
	case "resident.updated":
		if r := s.Residents[d.ID]; r != nil {
			if d.Name != "" {
				r.Name = d.Name
			}
			if d.Wake != nil {
				r.Wake = *d.Wake
			}
			if d.TokenHash != "" {
				r.TokenHash = d.TokenHash
			}
		}
	case "resident.removed":
		if r := s.Residents[d.ID]; r != nil {
			r.Active = false
		}
	case "task.created":
		s.bump(d.ID)
		s.Tasks[d.ID] = &Task{ID: d.ID, To: d.To, From: e.Actor, Title: d.Title, Body: d.Body, Status: "queued", CreatedAt: e.At, UpdatedAt: e.At, ParentID: d.ParentID}
	case "task.status":
		if t := s.Tasks[d.ID]; t != nil {
			t.Status, t.UpdatedAt = d.Status, e.At
			if d.Note != nil {
				t.Note = d.Note
			}
			if d.Result != nil {
				t.Result = d.Result
			}
		}
	case "question.asked":
		s.bump(d.ID)
		s.Questions[d.ID] = &Question{ID: d.ID, From: e.Actor, TaskID: d.TaskID, Text: d.Text, Options: d.Options, AskedAt: e.At}
	case "question.answered":
		if q := s.Questions[d.ID]; q != nil {
			a, at := d.Answer, e.At
			q.Answer, q.AnsweredAt = &a, &at
		}
	case "approval.requested":
		s.bump(d.ID)
		s.Approvals[d.ID] = &Approval{ID: d.ID, From: e.Actor, TaskID: d.TaskID, Action: d.Action, Detail: d.Detail, RequestedAt: e.At, ExpiresAt: *d.ExpiresAt}
	case "approval.decided":
		if a := s.Approvals[d.ID]; a != nil {
			at := e.At
			a.Decision, a.DecidedAt = d.Decision, &at
		}
	case "notice.posted":
		s.bump(d.ID)
		s.Notices[d.ID] = &Notice{ID: d.ID, From: e.Actor, Title: d.Title, Body: d.Body, URL: d.URL, PostedAt: e.At}
	case "notice.dismissed":
		if n := s.Notices[d.ID]; n != nil {
			n.Dismissed = true
		}
	case "message.sent":
		s.bump(d.ID)
		s.Messages[d.ID] = &Message{ID: d.ID, From: e.Actor, To: d.To, Text: d.Text, TaskID: d.TaskID, At: e.At}
	case "inbox.acked":
		set := s.acked[e.Actor]
		if set == nil {
			set = map[int64]bool{}
			s.acked[e.Actor] = set
		}
		for _, seq := range d.Seqs {
			set[seq] = true
		}
	case "wake.attempted":
		if r := s.Residents[d.Resident]; r != nil {
			r.LastWake = &WakeResult{At: e.At, OK: d.OK, Detail: d.Detail}
		}
	}
	s.events = append(s.events, e)
	to := s.recipient(e)
	if to != "" {
		s.inboxes[to] = append(s.inboxes[to], len(s.events)-1)
	}
	return to
}

// recipient says which resident an event is news for: that is the resident's inbox.
func (s *State) recipient(e Ev) string {
	d := e.D
	switch e.Type {
	case "task.created":
		return d.To
	case "message.sent":
		if s.Residents[d.To] != nil {
			return d.To
		}
	case "question.answered":
		if q := s.Questions[d.ID]; q != nil {
			return q.From
		}
	case "approval.decided":
		if a := s.Approvals[d.ID]; a != nil {
			return a.From
		}
	case "task.status":
		if t := s.Tasks[d.ID]; t != nil && e.Actor == Owner && t.To != Owner {
			return t.To
		}
	}
	return ""
}

// TaskRef lets a fresh agent session see which task a reply is about.
type TaskRef struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Status string  `json:"status"`
	Result *string `json:"result,omitempty"`
}

// Item is one entry of a resident's inbox.
type Item struct {
	Seq        int64     `json:"seq"`
	At         time.Time `json:"at"`
	From       string    `json:"from"`
	Kind       string    `json:"kind"`
	TaskID     string    `json:"taskId,omitempty"`
	Title      string    `json:"title,omitempty"`
	Text       string    `json:"text"`
	QuestionID string    `json:"questionId,omitempty"`
	Question   string    `json:"question,omitempty"`
	ApprovalID string    `json:"approvalId,omitempty"`
	Action     string    `json:"action,omitempty"`
	Task       *TaskRef  `json:"task,omitempty"`
	Acked      bool      `json:"acked"`
}

func (s *State) taskRef(id, resident string) *TaskRef {
	t := s.Tasks[id]
	if !t.readableBy(resident) {
		return nil
	}
	return &TaskRef{ID: t.ID, Title: t.Title, Status: t.Status, Result: t.Result}
}

func (s *State) item(e Ev, resident string) Item {
	d := e.D
	it := Item{Seq: e.Seq, At: e.At, From: e.Actor, Kind: e.Type}
	switch e.Type {
	case "task.created":
		it.Kind, it.TaskID, it.Title, it.Text = "task", d.ID, d.Title, d.Body
	case "message.sent":
		it.Kind, it.TaskID, it.Text, it.Task = "message", d.TaskID, d.Text, s.taskRef(d.TaskID, resident)
	case "question.answered":
		it.Kind, it.QuestionID, it.Text = "answer", d.ID, d.Answer
		if q := s.Questions[d.ID]; q != nil {
			it.TaskID, it.Question, it.Task = q.TaskID, q.Text, s.taskRef(q.TaskID, resident)
		}
	case "approval.decided":
		it.Kind, it.ApprovalID, it.Text = "decision", d.ID, d.Decision
		if a := s.Approvals[d.ID]; a != nil {
			it.TaskID, it.Action, it.Task = a.TaskID, a.Action, s.taskRef(a.TaskID, resident)
		}
	case "task.status":
		it.Kind, it.TaskID, it.Task = "task_update", d.ID, s.taskRef(d.ID, resident)
		it.Text = "owner set status to " + d.Status
		if d.Note != nil && *d.Note != "" {
			it.Text += ": " + *d.Note
		}
	}
	if it.TaskID != "" && !s.Tasks[it.TaskID].readableBy(resident) {
		it.TaskID = ""
	}
	return it
}

func (s *State) inbox(resident string, after int64, limit int) []Item {
	var out []Item
	for _, i := range s.inboxes[resident] {
		e := s.events[i]
		if e.Seq <= after {
			continue
		}
		if len(out) >= limit {
			break
		}
		it := s.item(e, resident)
		it.Acked = s.acked[resident][e.Seq]
		out = append(out, it)
	}
	return out
}

func (s *State) unacked(resident string) int {
	n := 0
	for _, i := range s.inboxes[resident] {
		if !s.acked[resident][s.events[i].Seq] {
			n++
		}
	}
	return n
}

// Need is something waiting on the owner.
type Need struct {
	Kind    string    `json:"kind"`
	ID      string    `json:"id"`
	From    string    `json:"from"`
	Text    string    `json:"text"`
	At      time.Time `json:"at"`
	TaskID  string    `json:"taskId,omitempty"`
	Options []string  `json:"options,omitempty"`
	order   int64
}

func (s *State) needsYou(now time.Time) []Need {
	var out []Need
	for _, q := range s.Questions {
		if q.Answer == nil {
			out = append(out, Need{order: s.order[q.ID], Kind: "question", ID: q.ID, From: q.From, Text: q.Text, At: q.AskedAt, TaskID: q.TaskID, Options: q.Options})
		}
	}
	for _, a := range s.Approvals {
		if a.Decision == "" && a.ExpiresAt.After(now) {
			text := a.Action
			if a.Detail != "" {
				text += ": " + a.Detail
			}
			out = append(out, Need{order: s.order[a.ID], Kind: "approval", ID: a.ID, From: a.From, Text: text, At: a.RequestedAt, TaskID: a.TaskID})
		}
	}
	for _, n := range s.Notices {
		if !n.Dismissed {
			out = append(out, Need{order: s.order[n.ID], Kind: "notice", ID: n.ID, From: n.From, Text: n.Title, At: n.PostedAt})
		}
	}
	for _, t := range s.Tasks {
		if t.To != Owner && (t.Status == "failed" || t.Status == "waiting") {
			text := t.Title
			if t.Note != nil && *t.Note != "" {
				text += ": " + *t.Note
			}
			out = append(out, Need{order: s.order[t.ID], Kind: "task." + t.Status, ID: t.ID, From: t.To, Text: text, At: t.UpdatedAt})
		}
	}
	SortNeeds(out)
	return out
}

// SortNeeds orders by time, then by log order, so equal timestamps keep the order they happened in.
func SortNeeds(n []Need) {
	sort.SliceStable(n, func(i, j int) bool {
		if !n[i].At.Equal(n[j].At) {
			return n[i].At.Before(n[j].At)
		}
		return n[i].order < n[j].order
	})
}

func recent[T any](m map[string]*T, at func(*T) time.Time, limit int) []T {
	all := make([]*T, 0, len(m))
	for _, v := range m {
		all = append(all, v)
	}
	slices.SortFunc(all, func(a, b *T) int { return at(b).Compare(at(a)) })
	out := make([]T, 0, min(limit, len(all)))
	for _, v := range all[:min(limit, len(all))] {
		out = append(out, *v)
	}
	return out
}
