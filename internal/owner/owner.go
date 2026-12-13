// Package owner is the owner's API for the Herdr mod and the CLI. Bind it to localhost or
// the tailnet; never expose it through the public tunnel.
package owner

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/progamesigner/ravens-rest/internal/events"
	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/oauth"
)

type API struct {
	Hub    *hub.Hub
	Events *events.Events
	OAuth  *oauth.Server
	Token  string
	Log    *slog.Logger
}

// PublicWake is a wake config without its secrets.
type PublicWake struct {
	Type      string `json:"type"`
	URL       string `json:"url,omitempty"`
	RoutineID string `json:"routineId,omitempty"`
	Terminal  string `json:"terminal,omitempty"`
	Command   string `json:"command,omitempty"`
}

type PublicResident struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Active     bool            `json:"active"`
	JoinedAt   time.Time       `json:"joinedAt"`
	LastSeenAt *time.Time      `json:"lastSeenAt,omitempty"`
	Wake       PublicWake      `json:"wake"`
	LastWake   *hub.WakeResult `json:"lastWake,omitempty"`
	Unacked    int             `json:"unacked"`
	Subscribed bool            `json:"subscribed"`
}

func (a *API) public(r hub.Resident) PublicResident {
	w := PublicWake{Type: r.Wake.Type, URL: r.Wake.URL, RoutineID: r.Wake.RoutineID, Terminal: r.Wake.Terminal}
	if len(r.Wake.Argv) > 0 {
		w.Command = r.Wake.Argv[0]
	}
	return PublicResident{ID: r.ID, Name: r.Name, Kind: r.Kind, Active: r.Active, JoinedAt: r.JoinedAt, LastSeenAt: r.LastSeenAt,
		Wake: w, LastWake: r.LastWake, Unacked: a.Hub.Unacked(r.ID), Subscribed: a.Events.Subscribed(r.ID)}
}

type State struct {
	hub.Snapshot
	Residents []PublicResident `json:"residents"`
}

// Snapshot is the owner's whole view, with pending OAuth connections among what needs them.
func (a *API) Snapshot() State {
	now := time.Now()
	s := State{Snapshot: a.Hub.Snapshot(now)}
	for _, r := range a.Hub.Residents() {
		s.Residents = append(s.Residents, a.public(r))
	}
	for _, p := range a.OAuth.Pending() {
		text := fmt.Sprintf("%s wants to connect, returning to %s · code %s", p.ClientName, p.RedirectHost, p.Code)
		s.NeedsYou = append(s.NeedsYou, hub.Need{Kind: "connect", ID: p.ID, From: p.ClientName, Text: text, At: p.Created})
	}
	hub.SortNeeds(s.NeedsYou)
	if s.Residents == nil {
		s.Residents = []PublicResident{}
	}
	if s.NeedsYou == nil {
		s.NeedsYou = []hub.Need{}
	}
	return s
}

func (a *API) Routes(mux *http.ServeMux) {
	route := func(pattern string, fn func(r *http.Request) (int, any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if a.Token == "" || subtle.ConstantTimeCompare([]byte(given), []byte(a.Token)) != 1 {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
			status, out, err := fn(r)
			if err != nil {
				var he *hub.Error
				if errors.As(err, &he) {
					codes := map[string]int{"not_found": 404, "conflict": 409, "forbidden": 403, "expired": 410, "too_large": 413}
					status := codes[he.Code]
					if status == 0 {
						status = http.StatusBadRequest
					}
					writeJSON(w, status, map[string]string{"error": he.Code, "message": he.Message})
					return
				}
				a.Log.Error("owner api", "path", r.URL.Path, "err", err)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
				return
			}
			writeJSON(w, status, out)
		})
	}
	ok := map[string]bool{"ok": true}

	route("GET /api/state", func(r *http.Request) (int, any, error) { return 200, a.Snapshot(), nil })
	route("GET /api/wait", func(r *http.Request) (int, any, error) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		secs, err := strconv.Atoi(r.URL.Query().Get("timeout"))
		if err != nil || secs <= 0 {
			secs = 25
		}
		changed := a.Hub.Changed()
		if a.Hub.Seq() <= since {
			select {
			case <-changed:
			case <-time.After(time.Duration(min(secs, 55)) * time.Second):
			case <-r.Context().Done():
			}
		}
		return 200, map[string]int64{"seq": a.Hub.Seq()}, nil
	})
	route("POST /api/residents", func(r *http.Request) (int, any, error) {
		in, err := body[hub.ResidentInput](r)
		if err != nil {
			return 0, nil, err
		}
		res, token, err := a.Hub.AddResident(in)
		if err != nil {
			return 0, nil, err
		}
		return 201, map[string]any{"resident": a.public(res), "token": token}, nil
	})
	route("PATCH /api/residents/{id}", func(r *http.Request) (int, any, error) {
		in, err := body[hub.ResidentPatch](r)
		if err != nil {
			return 0, nil, err
		}
		res, err := a.Hub.UpdateResident(r.PathValue("id"), in)
		return 200, a.public(res), err
	})
	route("DELETE /api/residents/{id}", func(r *http.Request) (int, any, error) {
		return 200, ok, a.Hub.RemoveResident(r.PathValue("id"))
	})
	route("POST /api/residents/{id}/token", func(r *http.Request) (int, any, error) {
		t, err := a.Hub.RotateToken(r.PathValue("id"))
		return 200, map[string]string{"token": t}, err
	})
	route("POST /api/residents/{id}/message", func(r *http.Request) (int, any, error) {
		in, err := body[struct {
			Text   string `json:"text"`
			TaskID string `json:"taskId"`
		}](r)
		if err != nil {
			return 0, nil, err
		}
		m, err := a.Hub.MessageResident(r.PathValue("id"), in.Text, in.TaskID)
		return 201, m, err
	})
	route("POST /api/tasks", func(r *http.Request) (int, any, error) {
		in, err := body[hub.DispatchInput](r)
		if err != nil {
			return 0, nil, err
		}
		t, err := a.Hub.Dispatch(in)
		return 201, t, err
	})
	route("POST /api/tasks/{id}/status", func(r *http.Request) (int, any, error) {
		in, err := body[struct {
			Status string `json:"status"`
			Note   string `json:"note"`
		}](r)
		if err != nil {
			return 0, nil, err
		}
		t, err := a.Hub.OwnerSetTask(r.PathValue("id"), in.Status, in.Note)
		return 200, t, err
	})
	route("POST /api/questions/{id}/answer", func(r *http.Request) (int, any, error) {
		in, err := body[struct {
			Answer string `json:"answer"`
		}](r)
		if err != nil {
			return 0, nil, err
		}
		q, err := a.Hub.AnswerQuestion(r.PathValue("id"), in.Answer)
		return 200, q, err
	})
	route("POST /api/approvals/{id}/decide", func(r *http.Request) (int, any, error) {
		in, err := body[struct {
			Decision string `json:"decision"`
		}](r)
		if err != nil {
			return 0, nil, err
		}
		ap, err := a.Hub.DecideApproval(r.PathValue("id"), in.Decision, time.Now())
		return 200, ap, err
	})
	route("POST /api/notices/{id}/dismiss", func(r *http.Request) (int, any, error) {
		return 200, ok, a.Hub.DismissNotice(r.PathValue("id"))
	})
	route("GET /api/connections", func(r *http.Request) (int, any, error) {
		g, err := a.OAuth.Grants()
		if g == nil {
			g = []oauth.Grant{}
		}
		return 200, map[string]any{"pending": a.OAuth.Pending(), "grants": g}, err
	})
	route("POST /api/connections/requests/{id}/approve", func(r *http.Request) (int, any, error) {
		in, err := body[struct {
			Resident string `json:"resident"`
			Name     string `json:"name"`
		}](r)
		if err != nil {
			return 0, nil, err
		}
		return 200, ok, a.OAuth.Approve(r.PathValue("id"), in.Resident, in.Name)
	})
	route("POST /api/connections/requests/{id}/deny", func(r *http.Request) (int, any, error) {
		return 200, ok, a.OAuth.Deny(r.PathValue("id"))
	})
	route("DELETE /api/connections/{id}", func(r *http.Request) (int, any, error) {
		if !a.OAuth.Revoke(r.PathValue("id")) {
			return 0, nil, &hub.Error{Code: "not_found", Message: "no active connection " + r.PathValue("id")}
		}
		return 200, ok, nil
	})
}

func body[T any](r *http.Request) (T, error) {
	var v T
	raw, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return v, err
	}
	if len(raw) > 1<<20 {
		return v, &hub.Error{Code: "too_large", Message: "body exceeds 1 MiB"}
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, &hub.Error{Code: "invalid", Message: "invalid JSON"}
	}
	return v, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
