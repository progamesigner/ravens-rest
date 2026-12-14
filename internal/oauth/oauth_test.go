package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func testServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ravens.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h, err := hub.New(context.Background(), st, log)
	if err != nil {
		t.Fatal(err)
	}
	return New(h, st.DB(), log, Config{Issuer: "https://hub.example", AllowInsecure: true}), st
}

func mustExec(t *testing.T, s *Server, q string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func registration(s *Server) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.register(w, httptest.NewRequest("POST", "/oauth/register", strings.NewReader(`{"redirect_uris":["https://app.example/cb"]}`)))
	return w
}

func issueTokens(t *testing.T, s *Server) (url.Values, map[string]string) {
	t.Helper()
	w := registration(s)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var reg client
	if err := json.Unmarshal(w.Body.Bytes(), &reg); err != nil {
		t.Fatal(err)
	}
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	s.reqs["request"] = &Request{ClientID: reg.ID, ClientName: "app", Status: "pending", Expires: s.now().Add(requestTTL), redirectURI: "https://app.example/cb", resource: "https://hub.example/mcp", challenge: base64.RawURLEncoding.EncodeToString(sum[:])}
	if err := s.Approve("request", "", "app"); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(s.targetLocked(s.reqs["request"]))
	f := url.Values{"grant_type": {"authorization_code"}, "client_id": {reg.ID}, "code": {u.Query().Get("code")}, "code_verifier": {verifier}}
	w = tokenRequest(s, f)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{"access_token": body["access_token"].(string), "refresh_token": body["refresh_token"].(string)}
	return f, tokens
}

func tokenRequest(s *Server, f url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.token(w, r)
	return w
}

func TestRemovedResidentDoesNotRecoverConnections(t *testing.T) {
	s, _ := testServer(t)
	f, tokens := issueTokens(t, s)
	original := s.hub.Residents()[0].ID
	mustExec(t, s, `INSERT INTO event_subs VALUES ('sub', ?, 'app', 'https://app.example/events', 'secret', ?)`, original, s.now().Add(time.Hour).UnixMilli())
	mustExec(t, s, `INSERT INTO verified_callbacks VALUES (?, 'https://app.example/events', ?)`, original, s.now().UnixMilli())
	if err := s.hub.RemoveResident(original); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.hub.AddResident(hub.ResidentInput{Name: "app"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Authenticate(httptest.NewRequest("GET", "https://hub.example/mcp", nil), tokens["access_token"]); ok {
		t.Error("old access token revived")
	}
	if w := tokenRequest(s, url.Values{"grant_type": {"refresh_token"}, "client_id": f["client_id"], "refresh_token": {tokens["refresh_token"]}}); w.Code != 400 {
		t.Error("old refresh token revived", w.Code)
	}
	for _, table := range []string{"event_subs", "verified_callbacks"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE resident = ?`, original).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Error(table, "retained removed resident's subscriptions")
		}
	}
}

func TestRegistrationReclaimsUnconsentedClients(t *testing.T) {
	s, _ := testServer(t)
	now := time.Now()
	s.nowFor = func() time.Time { return now }
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		if _, err := tx.Exec(`INSERT INTO oauth_clients VALUES (?, '', 'app', '["https://app.example/cb"]', ?)`, fmt.Sprint(i), now.Add(-25*time.Hour).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO oauth_grants VALUES ('grant', '0', 'app', 'app.example', 'app', 'https://hub.example/mcp', ?, NULL)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.client(httptest.NewRequest("GET", "/", nil), "1"); err == nil {
		t.Fatal("expired unconsented client remains usable")
	}
	if w := registration(s); w.Code != 201 {
		t.Fatal("unconsented registrations must expire", w.Code, w.Body.String())
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM oauth_clients`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatal("keep consented clients, reclaim the others", n)
	}
	if _, err := s.client(httptest.NewRequest("GET", "/", nil), "0"); err != nil {
		t.Fatal("consented registration expired", err)
	}
}

func TestRegistrationRateLimit(t *testing.T) {
	s, _ := testServer(t)
	now := time.Now()
	s.nowFor = func() time.Time { return now }
	for i := 0; i < 20; i++ {
		if w := registration(s); w.Code != 201 {
			t.Fatal(i, w.Code)
		}
	}
	restarted := New(s.hub, s.db, s.log, s.cfg)
	restarted.nowFor = s.nowFor
	if w := registration(restarted); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("registration burst must stay limited across restart", w.Code)
	}
	now = now.Add(time.Minute)
	if w := registration(s); w.Code != 201 {
		t.Fatal("rate limit must recover", w.Code)
	}
}

func TestSpentCodeReplayAfterRestartRevokesGrant(t *testing.T) {
	s, st := testServer(t)
	f, tokens := issueTokens(t, s)
	var path string
	// Reopen the real database to exercise persistence across connections.
	if err := s.db.QueryRow(`PRAGMA database_list`).Scan(new(int), new(string), &path); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restarted := New(s.hub, reopened.DB(), s.log, s.cfg)
	if w := tokenRequest(restarted, f); w.Code != 400 {
		t.Fatal("replayed code accepted", w.Code)
	}
	if _, ok := restarted.Authenticate(httptest.NewRequest("GET", "https://hub.example/mcp", nil), tokens["access_token"]); ok {
		t.Fatal("replay after restart did not revoke access token")
	}
	if w := tokenRequest(restarted, url.Values{"grant_type": {"refresh_token"}, "client_id": f["client_id"], "refresh_token": {tokens["refresh_token"]}}); w.Code != 400 {
		t.Fatal("refresh token survived replay", w.Code)
	}
}

func TestMetadataCacheEvicts(t *testing.T) {
	s, _ := testServer(t)
	now := time.Now()
	s.nowFor = func() time.Time { return now }
	doc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(client{ID: "http://" + r.Host + r.URL.Path, RedirectURIs: []string{"https://app.example/cb"}})
	}))
	defer doc.Close()
	for i := 0; i < 140; i++ {
		id := fmt.Sprintf("%s/%d", doc.URL, i)
		if _, err := s.metadataClient(httptest.NewRequest("GET", "/", nil), id); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.cimd) > 128 {
		t.Error("metadata cache is unbounded", len(s.cimd))
	}
	now = now.Add(cimdTTL)
	if _, err := s.metadataClient(httptest.NewRequest("GET", "/", nil), doc.URL+"/new"); err != nil {
		t.Fatal(err)
	}
	if len(s.cimd) != 1 {
		t.Fatal("expired metadata was retained", len(s.cimd))
	}
}

func TestSpentCodeRetentionExpires(t *testing.T) {
	s, _ := testServer(t)
	now := time.Now()
	s.nowFor = func() time.Time { return now }
	f, _ := issueTokens(t, s)
	var storedHash string
	if err := s.db.QueryRow(`SELECT hash FROM oauth_spent_codes`).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if storedHash != hash(f.Get("code")) {
		t.Fatal("spent code must be stored as its hash")
	}
	now = now.Add(refreshTTL)
	if w := tokenRequest(s, f); w.Code != 400 {
		t.Fatal("expired replay accepted", w.Code)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM oauth_spent_codes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("expired spent codes were not reclaimed", n)
	}
}

func TestApproveRejectsClosedRequestsWithoutCreatingResidents(t *testing.T) {
	for _, status := range []string{"denied", "approved", "expired"} {
		t.Run(status, func(t *testing.T) {
			s, _ := testServer(t)
			req := &Request{ClientName: "app", Status: "pending", Expires: s.now().Add(requestTTL), redirectURI: "https://app.example/cb"}
			s.reqs["request"] = req
			switch status {
			case "denied":
				if err := s.Deny("request"); err != nil {
					t.Fatal(err)
				}
			case "approved":
				req.Status = "approved"
			case "expired":
				req.Expires = s.now().Add(-time.Second)
			}
			if err := s.Approve("request", "", ""); !hub.IsCode(err, "not_found") {
				t.Fatalf("approve: %v", err)
			}
			if residents := s.hub.Residents(); len(residents) != 0 {
				t.Fatalf("rejected approval created %d residents", len(residents))
			}
		})
	}
}

func TestApproveAndDenyClaimTheSameRequest(t *testing.T) {
	s, _ := testServer(t)
	w := registration(s)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var reg client
	if err := json.Unmarshal(w.Body.Bytes(), &reg); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("app-%d", i)
		s.reqs[name] = &Request{ClientID: reg.ID, ClientName: name, Status: "pending", Expires: s.now().Add(requestTTL), redirectURI: "https://app.example/cb"}
		start := make(chan struct{})
		approved, denied := make(chan error, 1), make(chan error, 1)
		go func() { <-start; approved <- s.Approve(name, "", "") }()
		go func() { <-start; denied <- s.Deny(name) }()
		close(start)
		approveErr, denyErr := <-approved, <-denied
		var residentErr error = &hub.Error{Code: "not_found"}
		for _, r := range s.hub.Residents() {
			if r.Name == name {
				residentErr = nil
			}
		}
		if approveErr == nil {
			if !hub.IsCode(denyErr, "not_found") || residentErr != nil {
				t.Fatalf("approved: deny=%v resident=%v", denyErr, residentErr)
			}
		} else if !hub.IsCode(approveErr, "not_found") || denyErr != nil || !hub.IsCode(residentErr, "not_found") {
			t.Fatalf("denied: approve=%v deny=%v resident=%v", approveErr, denyErr, residentErr)
		}
	}
}

func gateClock(t *testing.T, s *Server, call int) (<-chan struct{}, func()) {
	t.Helper()
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(resume) }) }
	t.Cleanup(release)
	now := s.now()
	calls := 0
	s.nowFor = func() time.Time {
		calls++
		if calls == call {
			close(entered)
			<-resume
		}
		return now
	}
	return entered, release
}

func TestAuthenticateDoesNotRebindRemovedResident(t *testing.T) {
	s, _ := testServer(t)
	_, tokens := issueTokens(t, s)
	original := s.hub.Residents()[0].ID
	entered, release := gateClock(t, s, 1)
	done := make(chan bool, 1)
	go func() {
		_, ok := s.Authenticate(httptest.NewRequest("GET", "https://hub.example/mcp", nil), tokens["access_token"])
		done <- ok
	}()
	<-entered
	if err := s.hub.RemoveResident(original); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.hub.AddResident(hub.ResidentInput{Name: "app"}); err != nil {
		t.Fatal(err)
	}
	release()
	if <-done {
		t.Fatal("old access token authenticated as the replacement resident")
	}
}

func TestApproveDoesNotGrantReplacementResident(t *testing.T) {
	for _, existing := range []bool{true, false} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			s, _ := testServer(t)
			_, _ = issueTokens(t, s)
			req := *s.reqs["request"]
			req.Status, req.redirect = "pending", ""
			s.reqs["second"] = &req
			resident, name := s.hub.Residents()[0].ID, ""
			if !existing {
				resident, name = "", "new-app"
			}
			entered, release := gateClock(t, s, 2)
			done := make(chan error, 1)
			go func() { done <- s.Approve("second", resident, name) }()
			<-entered
			if !existing {
				for _, r := range s.hub.Residents() {
					if r.Name == "new-app" {
						resident = r.ID
					}
				}
			}
			old, _ := s.hub.Resident(resident)
			nameOfResident := old.Name
			if err := s.hub.RemoveResident(resident); err != nil {
				t.Fatal(err)
			}
			replacement, _, err := s.hub.AddResident(hub.ResidentInput{Name: nameOfResident})
			if err != nil {
				t.Fatal(err)
			}
			release()
			if err := <-done; !hub.IsCode(err, "not_found") {
				t.Errorf("approve removed resident: %v", err)
			}
			if replacement, err := s.hub.Resident(replacement.ID); err != nil || replacement.Name != nameOfResident {
				t.Fatalf("replacement resident lost: %+v, %v", replacement, err)
			}
			if req.Status != "pending" || req.redirect != "" {
				t.Error("rejected approval issued a redirect")
			}
			grants, err := s.Grants()
			if err != nil {
				t.Fatal(err)
			}
			if len(grants) != 1 || len(s.codes) != 0 {
				t.Fatalf("rejected approval left grants=%d codes=%d", len(grants), len(s.codes))
			}
		})
	}
}

func TestApproveGrantFailureCleansUpOnlyNewResident(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			s, _ := testServer(t)
			_, _ = issueTokens(t, s)
			req := *s.reqs["request"]
			req.Status, req.redirect = "pending", ""
			s.reqs["second"] = &req
			resident, name := "", "new-app"
			if existing {
				resident, name = s.hub.Residents()[0].ID, ""
			}
			mustExec(t, s, `CREATE TRIGGER fail_grant BEFORE INSERT ON oauth_grants BEGIN SELECT RAISE(FAIL, 'simulated grant write failure'); END`)
			if err := s.Approve("second", resident, name); err == nil || !strings.Contains(err.Error(), "simulated grant write failure") {
				t.Fatalf("approve grant failure: %v", err)
			}
			if len(s.hub.Residents()) != 1 {
				t.Fatal("failed approval left a new resident")
			}
			if _, err := s.hub.Resident(s.hub.Residents()[0].ID); err != nil {
				t.Fatalf("failed approval removed existing resident: %v", err)
			}
			grants, err := s.Grants()
			if err != nil {
				t.Fatal(err)
			}
			if req.Status != "pending" || req.redirect != "" || len(grants) != 1 || len(s.codes) != 0 {
				t.Fatalf("failed approval: request=%+v grants=%d codes=%d", req, len(grants), len(s.codes))
			}
			mustExec(t, s, `DROP TRIGGER fail_grant`)
			if err := s.Approve("second", resident, name); err != nil {
				t.Fatalf("retry approval: %v", err)
			}
			if req.Status != "approved" {
				t.Fatalf("retry status: %s", req.Status)
			}
		})
	}
}

func TestApproveGeneratesNewIDForSameName(t *testing.T) {
	s, _ := testServer(t)
	_, _ = issueTokens(t, s)
	old := s.hub.Residents()[0]
	if err := s.hub.RemoveResident(old.ID); err != nil {
		t.Fatal(err)
	}
	req := *s.reqs["request"]
	req.Status, req.redirect = "pending", ""
	s.reqs["second"] = &req
	if err := s.Approve("second", "", old.Name); err != nil {
		t.Fatal(err)
	}
	residents := s.hub.Residents()
	if len(residents) != 1 || residents[0].ID == old.ID || residents[0].Name != old.Name {
		t.Fatalf("OAuth replacement: %+v", residents)
	}
}
