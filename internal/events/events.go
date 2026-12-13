// Package events implements the MCP Events extension (io.modelcontextprotocol/events):
// a resident's inbox delivered as signed webhooks, or read by polling.
package events

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/inflight"
	"github.com/progamesigner/ravens-rest/internal/jsonrpc"
	"github.com/progamesigner/ravens-rest/internal/netguard"
	"github.com/progamesigner/ravens-rest/internal/webhooks"
)

const (
	Extension = "io.modelcontextprotocol/events"
	EventName = "inbox.message"
	maxBody   = 256 * 1024
)

const (
	defaultTTL = time.Hour
	minTTL     = time.Minute
	maxTTL     = 24 * time.Hour
)

var eventTypes = []map[string]any{{
	"name":        EventName,
	"description": "A new item in your Raven's Rest inbox: a task, a message, an answer to your question, or an approval decision. Call the inbox tool to read and ack it.",
	"delivery":    []string{"webhook", "poll"},
	"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
	"payloadSchema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"seq": map[string]any{"type": "integer"}, "kind": map[string]any{"type": "string"}, "from": map[string]any{"type": "string"},
			"taskId": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"},
		},
		"required": []string{"seq", "kind"},
	},
}}

// Delivery records one POST attempt; tests and the owner read it.
type Delivery struct {
	SubID     string
	WebhookID string
	Attempt   int
	Status    int
}

type sub struct {
	id, resident, name, url, secret string
}

type Options struct {
	// AllowInsecure permits http and private callback addresses. Tests only.
	AllowInsecure bool
	// Backoff before retry n (1-based); defaults to 250ms·2ⁿ.
	Backoff func(n int) time.Duration
}

type Events struct {
	hub    *hub.Hub
	db     *sql.DB
	log    *slog.Logger
	opts   Options
	client *http.Client
	wg     inflight.Group
	mu     sync.Mutex
	log_   []Delivery
}

func New(h *hub.Hub, db *sql.DB, log *slog.Logger, opts Options) *Events {
	ev := &Events{hub: h, db: db, log: log, opts: opts, client: netguard.Client(10 * time.Second)}
	if opts.AllowInsecure {
		ev.client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if ev.opts.Backoff == nil {
		ev.opts.Backoff = func(n int) time.Duration { return 250 * time.Millisecond << n }
	}
	h.On(ev.onNote)
	return ev
}

func (ev *Events) Deliveries() []Delivery {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	return append([]Delivery(nil), ev.log_...)
}

// Settle waits for deliveries already started (tests and shutdown).
func (ev *Events) Settle() { ev.wg.Wait() }

func (ev *Events) List() map[string]any { return map[string]any{"events": eventTypes} }

type Params struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Cursor    *string         `json:"cursor"`
	MaxEvents int             `json:"maxEvents"`
	TTLMs     *int64          `json:"ttlMs"`
	Delivery  struct {
		Mode   string `json:"mode"`
		URL    string `json:"url"`
		Secret string `json:"secret"`
	} `json:"delivery"`
}

func checkName(name string) error {
	if name != EventName {
		return jsonrpc.Errorf(jsonrpc.NotFound, "unknown event "+name, map[string]string{"kind": "event"})
	}
	return nil
}

// Occurrence is one event as MCP Events delivers it.
func Occurrence(it hub.Item) map[string]any {
	text := it.Text
	if len(text) > 8000 {
		text = text[:8000]
	}
	return map[string]any{
		"eventId":   "evt_" + strconv.FormatInt(it.Seq, 10),
		"name":      EventName,
		"timestamp": it.At,
		"data":      map[string]any{"seq": it.Seq, "kind": it.Kind, "from": it.From, "taskId": it.TaskID, "title": it.Title, "text": text},
		"cursor":    strconv.FormatInt(it.Seq, 10),
	}
}

func (ev *Events) Poll(resident string, p Params, authenticated ...hub.Resident) (map[string]any, error) {
	if err := checkName(p.Name); err != nil {
		return nil, err
	}
	// Read the watermark first so an empty page cannot skip a concurrent arrival.
	watermark := ev.hub.Seq()
	after := watermark
	if p.Cursor != nil {
		n, err := strconv.ParseInt(*p.Cursor, 10, 64)
		if err != nil || n < 0 {
			return nil, jsonrpc.Errorf(jsonrpc.InvalidParams, "bad cursor", nil)
		}
		after = n
	}
	limit := p.MaxEvents
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	var items []hub.Item
	if len(authenticated) > 0 {
		var err error
		items, _, err = ev.hub.InboxFor(authenticated[0], after, limit+1)
		if err != nil {
			return nil, err
		}
	} else {
		items = ev.hub.Inbox(resident, after, limit+1)
	}
	page := items[:min(limit, len(items))]
	out := make([]map[string]any, 0, len(page))
	cursor := max(after, watermark)
	for _, it := range page {
		out = append(out, Occurrence(it))
	}
	if len(page) > 0 {
		cursor = page[len(page)-1].Seq
	}
	return map[string]any{"events": out, "cursor": strconv.FormatInt(cursor, 10), "truncated": false, "hasMore": len(items) > limit, "nextPollMs": 30000}, nil
}

func subID(resident, url, name string, args json.RawMessage) string {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	raw, _ := json.Marshal([]any{resident, url, name, args})
	sum := sha256.Sum256(raw)
	return "sub_" + hex.EncodeToString(sum[:])[:24]
}

func (ev *Events) checkURL(ctx context.Context, raw string) error {
	if raw == "" {
		return jsonrpc.Errorf(jsonrpc.InvalidParams, "delivery.url is required", nil)
	}
	if ev.opts.AllowInsecure {
		return nil
	}
	if err := netguard.CheckURL(ctx, raw); err != nil {
		return jsonrpc.Errorf(jsonrpc.InvalidParams, "delivery.url "+err.Error(), nil)
	}
	return nil
}

// Subscribe upserts a webhook subscription. A new callback URL must echo a challenge first.
func (ev *Events) Subscribe(ctx context.Context, resident string, p Params, authenticated ...hub.Resident) (map[string]any, error) {
	if err := checkName(p.Name); err != nil {
		return nil, err
	}
	live, err := ev.hub.Resident(resident)
	if err != nil {
		return nil, err
	}
	if len(authenticated) > 0 {
		live = authenticated[0]
	}
	if err := ev.hub.WithLiveResident(live, func() error { return nil }); err != nil {
		return nil, err
	}
	d := p.Delivery
	if d.Mode != "webhook" {
		return nil, jsonrpc.Errorf(jsonrpc.InvalidParams, "only webhook delivery is supported by events/subscribe", nil)
	}
	if _, err := webhooks.Key(d.Secret); err != nil {
		return nil, jsonrpc.Errorf(jsonrpc.InvalidParams, "delivery.secret must be whsec_ + base64 of 24-64 bytes", nil)
	}
	if err := ev.checkURL(ctx, d.URL); err != nil {
		return nil, err
	}
	s := sub{id: subID(resident, d.URL, p.Name, p.Arguments), resident: resident, name: p.Name, url: d.URL, secret: d.Secret}
	var one int
	err = ev.db.QueryRowContext(ctx, `SELECT 1 FROM verified_callbacks WHERE resident = ? AND url = ?`, resident, d.URL).Scan(&one)
	needsVerification := errors.Is(err, sql.ErrNoRows)
	if needsVerification {
		if err := ev.verify(ctx, s); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	ttl := defaultTTL
	if p.TTLMs != nil {
		ttl = min(max(time.Duration(*p.TTLMs)*time.Millisecond, minTTL), maxTTL)
	}
	expires := time.Now().Add(ttl).UTC().Truncate(time.Millisecond)
	if err := ev.hub.WithLiveResident(live, func() error {
		if needsVerification {
			if _, err := ev.db.ExecContext(ctx, `INSERT OR REPLACE INTO verified_callbacks (resident, url, at_ms) VALUES (?, ?, ?)`, resident, d.URL, time.Now().UnixMilli()); err != nil {
				return err
			}
		}
		_, err := ev.db.ExecContext(ctx, `INSERT OR REPLACE INTO event_subs (id, resident, name, url, secret, expires_ms) VALUES (?, ?, ?, ?, ?, ?)`,
			s.id, resident, s.name, s.url, s.secret, expires.UnixMilli())
		return err
	}); err != nil {
		return nil, err
	}
	return map[string]any{"id": s.id, "refreshBefore": expires, "cursor": strconv.FormatInt(ev.hub.Seq(), 10), "truncated": false}, nil
}

func (ev *Events) verify(ctx context.Context, s sub) error {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	challenge := hex.EncodeToString(b)
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	status, body := ev.post(ctx, s, "msg_verification_"+hex.EncodeToString(id), map[string]string{"type": "verification", "challenge": challenge}, 1)
	var echo struct {
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(body, &echo)
	if status >= 200 && status < 300 && subtle.ConstantTimeCompare([]byte(echo.Challenge), []byte(challenge)) == 1 {
		return nil
	}
	reason := "challenge_failed"
	if status <= 0 {
		reason = "connection_refused"
	}
	return jsonrpc.Errorf(jsonrpc.CallbackEndpoint, "callback verification failed", map[string]string{"reason": reason})
}

func (ev *Events) Unsubscribe(ctx context.Context, resident string, p Params, authenticated ...hub.Resident) (map[string]any, error) {
	if err := checkName(p.Name); err != nil {
		return nil, err
	}
	remove := func() error {
		_, err := ev.db.ExecContext(ctx, `DELETE FROM event_subs WHERE resident = ? AND name = ? AND url = ?`, resident, p.Name, p.Delivery.URL)
		return err
	}
	var err error
	if len(authenticated) > 0 {
		err = ev.hub.WithLiveResident(authenticated[0], remove)
	} else {
		err = remove()
	}
	return map[string]any{}, err
}

// Subscribed reports whether the resident has a live subscription.
func (ev *Events) Subscribed(resident string) bool {
	var n int
	_ = ev.db.QueryRow(`SELECT COUNT(*) FROM event_subs WHERE resident = ? AND expires_ms > ?`, resident, time.Now().UnixMilli()).Scan(&n)
	return n > 0
}

func (ev *Events) onNote(n hub.Note) {
	if n.Recipient == "" {
		return
	}
	rows, err := ev.db.Query(`SELECT id, name, url, secret FROM event_subs WHERE resident = ? AND name = ? AND expires_ms > ?`, n.Recipient, EventName, time.Now().UnixMilli())
	if err != nil {
		ev.log.Error("load subscriptions", "err", err)
		return
	}
	var subs []sub
	for rows.Next() {
		s := sub{resident: n.Recipient}
		if err := rows.Scan(&s.id, &s.name, &s.url, &s.secret); err == nil {
			subs = append(subs, s)
		}
	}
	_ = rows.Close()
	occ := Occurrence(*n.Item)
	for _, s := range subs {
		ev.wg.Add()
		go func() {
			defer ev.wg.Done()
			status, _ := ev.post(context.Background(), s, occ["eventId"].(string), occ, 4)
			ev.hub.RecordWake(s.resident, "mcp_events", status >= 200 && status < 300, "HTTP "+strconv.Itoa(status))
			if status == http.StatusGone {
				_, _ = ev.db.Exec(`DELETE FROM event_subs WHERE id = ?`, s.id)
			}
		}()
	}
}

// post delivers with retries; 2xx, 410 and 413 end it. A status of -1 means no response.
func (ev *Events) post(ctx context.Context, s sub, webhookID string, payload any, attempts int) (int, []byte) {
	body, _ := json.Marshal(payload)
	if len(body) > maxBody {
		return http.StatusRequestEntityTooLarge, nil
	}
	for attempt := 1; ; attempt++ {
		status, resp := -1, []byte(nil)
		headers, err := webhooks.Sign(s.secret, webhookID, body, time.Now())
		if err == nil {
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
			req.Header = headers
			req.Header.Set("content-type", "application/json")
			req.Header.Set("x-mcp-subscription-id", s.id)
			if res, err := ev.client.Do(req); err == nil {
				resp, _ = io.ReadAll(io.LimitReader(res.Body, 64*1024))
				_ = res.Body.Close()
				status = res.StatusCode
			}
		}
		ev.mu.Lock()
		ev.log_ = append(ev.log_, Delivery{SubID: s.id, WebhookID: webhookID, Attempt: attempt, Status: status})
		ev.mu.Unlock()
		done := (status >= 200 && status < 300) || status == http.StatusGone || status == http.StatusRequestEntityTooLarge
		if done || attempt >= attempts {
			return status, resp
		}
		time.Sleep(ev.opts.Backoff(attempt))
	}
}
