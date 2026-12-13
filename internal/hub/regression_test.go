package hub

import (
	"testing"
	"time"
)

func TestDoUnlocksAfterPanic(t *testing.T) {
	h := &Hub{}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("command did not panic")
			}
		}()
		_ = h.do(func(func(string, string, Data) error) error { panic("command failed") })
	}()
	if !h.mu.TryLock() {
		t.Fatal("panic left the hub locked")
	}
	h.mu.Unlock()
}

func TestInboxHidesUnreadableTaskReferences(t *testing.T) {
	s := newState()
	result := "private result"
	s.Tasks["T-1"] = &Task{ID: "T-1", To: "alice", From: Owner, Title: "private", Result: &result}
	s.Residents["bob"] = &Resident{ID: "bob"}
	s.Questions["Q-1"] = &Question{ID: "Q-1", From: "bob", TaskID: "T-1"}
	s.Approvals["A-1"] = &Approval{ID: "A-1", From: "bob", TaskID: "T-1"}
	for i, e := range []Ev{
		{Type: "question.answered", Actor: Owner, D: Data{ID: "Q-1", Answer: "yes"}},
		{Type: "approval.decided", Actor: Owner, D: Data{ID: "A-1", Decision: "approve"}},
		{Type: "message.sent", Actor: Owner, D: Data{ID: "M-1", To: "bob", TaskID: "T-1", Text: "hello"}},
	} {
		e.Seq, e.At = int64(i+1), time.Now()
		s.apply(e)
	}
	items := s.inbox("bob", 0, 100)
	if len(items) != 3 {
		t.Fatal(items)
	}
	for _, item := range items {
		if item.Task != nil || item.TaskID != "" {
			t.Errorf("%s leaked task: %+v", item.Kind, item.Task)
		}
	}
}

func TestInboxKeepsReadableTaskReferences(t *testing.T) {
	s := newState()
	result := "done"
	s.Tasks["T-1"] = &Task{ID: "T-1", To: "alice", From: "bob", Title: "shared", Result: &result}
	s.Residents["bob"] = &Resident{ID: "bob"}
	s.Questions["Q-1"] = &Question{ID: "Q-1", From: "bob", TaskID: "T-1"}
	s.apply(Ev{Seq: 1, Type: "question.answered", Actor: Owner, D: Data{ID: "Q-1", Answer: "yes"}})
	items := s.inbox("bob", 0, 100)
	if len(items) != 1 || items[0].TaskID != "T-1" || items[0].Task == nil || *items[0].Task.Result != result {
		t.Fatal(items)
	}
}
