// Package oauth makes the hub its own OAuth 2.1 authorization server, as the MCP
// authorization spec (2026-07-28) describes, for clients that only connect with OAuth
// (ChatGPT, Gemini, Muse). The owner approves every connection and picks the resident
// it acts as. Clients register by Client ID Metadata Document or dynamic registration.
package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/netguard"
)

const (
	Scope             = "ravens"
	accessTTL         = time.Hour
	refreshTTL        = 60 * 24 * time.Hour
	codeTTL           = 5 * time.Minute
	requestTTL        = 15 * time.Minute
	cimdTTL           = 10 * time.Minute
	maxClients        = 1000
	maxCIMD           = 128
	registrationTTL   = 24 * time.Hour
	registrationBurst = 20
	maxAttempts       = 5
)

type Config struct {
	// Issuer is the public base URL, e.g. https://ravens.example.com. Empty: taken from each request.
	Issuer     string
	OwnerToken string
	// AllowInsecure lets Client ID Metadata Documents come from http and private addresses. Tests only.
	AllowInsecure bool
}

// Request is an authorization waiting for the owner.
type Request struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	ClientID     string    `json:"clientId"`
	ClientName   string    `json:"clientName"`
	RedirectHost string    `json:"redirectHost"`
	Localhost    bool      `json:"localhost"`
	Created      time.Time `json:"created"`
	Expires      time.Time `json:"expires"`
	Status       string    `json:"status"`
	redirectURI  string
	state        string
	challenge    string
	resource     string
	issuer       string
	csrf         string
	attempts     int
	grant        string
	redirect     string
}

type authCode struct {
	grant, clientID, redirectURI, challenge, resource string
	expires                                           time.Time
}

type client struct {
	ID           string   `json:"client_id"`
	Name         string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
	secretHash   string
}

type Server struct {
	hub    *hub.Hub
	db     *sql.DB
	log    *slog.Logger
	cfg    Config
	fetch  *http.Client
	mu     sync.Mutex
	reqs   map[string]*Request
	codes  map[string]*authCode
	cimd   map[string]cimdEntry
	nowFor func() time.Time
}

type cimdEntry struct {
	c       client
	fetched time.Time
}

func New(h *hub.Hub, db *sql.DB, log *slog.Logger, cfg Config) *Server {
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	s := &Server{hub: h, db: db, log: log, cfg: cfg, fetch: netguard.Client(10 * time.Second),
		reqs: map[string]*Request{}, codes: map[string]*authCode{}, cimd: map[string]cimdEntry{}, nowFor: time.Now}
	if cfg.AllowInsecure {
		s.fetch = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return s
}

func (s *Server) now() time.Time { return s.nowFor() }

func random(prefix string, n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func hash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// Issuer is the authorization server's identifier for a request on the public port.
func (s *Server) Issuer(r *http.Request) string {
	if s.cfg.Issuer != "" {
		return s.cfg.Issuer
	}
	// OAuth needs https off this machine, and some tunnels terminate TLS without saying so.
	scheme := "https"
	proto := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]))
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if r.TLS == nil && (proto == "http" || (proto == "" && isLoopback(strings.Trim(host, "[]")))) {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

// Resource is the canonical URI of the MCP endpoint, the audience of every access token.
func (s *Server) Resource(r *http.Request) string { return s.Issuer(r) + "/mcp" }

func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.serverMetadata)
	mux.HandleFunc("GET /.well-known/openid-configuration", s.serverMetadata)
	mux.HandleFunc("POST /oauth/register", s.register)
	mux.HandleFunc("GET /oauth/authorize", s.authorize)
	mux.HandleFunc("POST /oauth/authorize", s.consent)
	mux.HandleFunc("GET /oauth/authorize/continue", s.continueAuth)
	mux.HandleFunc("GET /oauth/authorize/approve", s.approveForm)
	mux.HandleFunc("POST /oauth/token", s.token)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) protectedResource(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.Resource(r),
		"authorization_servers":    []string{s.Issuer(r)},
		"scopes_supported":         []string{Scope},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Raven's Rest",
	})
}

func (s *Server) serverMetadata(w http.ResponseWriter, r *http.Request) {
	iss := s.Issuer(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         iss,
		"authorization_endpoint":                         iss + "/oauth/authorize",
		"token_endpoint":                                 iss + "/oauth/token",
		"registration_endpoint":                          iss + "/oauth/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
		"scopes_supported":                               []string{Scope},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

// Challenge answers an unauthenticated MCP request so the client can discover how to sign in.
func (s *Server) Challenge(w http.ResponseWriter, r *http.Request, invalid bool) {
	v := fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp", scope="%s"`, s.Issuer(r), Scope)
	if invalid {
		v += `, error="invalid_token"`
	}
	w.Header().Set("WWW-Authenticate", v)
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
}

// Authenticate maps an OAuth access token to its resident, if it was issued for this resource.
func (s *Server) Authenticate(r *http.Request, token string) (hub.Resident, bool) {
	var resident, resource string
	var expires int64
	var revoked sql.NullInt64
	err := s.db.QueryRowContext(r.Context(), `SELECT g.resident, g.resource, t.expires_ms, g.revoked_ms FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id WHERE t.hash = ? AND t.kind = 'access'`,
		hash(token)).Scan(&resident, &resource, &expires, &revoked)
	if err != nil || revoked.Valid || s.now().UnixMilli() >= expires || resource != s.Resource(r) {
		return hub.Resident{}, false
	}
	res, err := s.hub.Resident(resident)
	if err != nil {
		return hub.Resident{}, false
	}
	err = s.hub.WithLiveResident(res, func() error {
		var valid int
		return s.db.QueryRowContext(r.Context(), `SELECT 1 FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id WHERE t.hash = ? AND t.kind = 'access' AND g.resident = ? AND g.resource = ? AND t.expires_ms > ? AND g.revoked_ms IS NULL`,
			hash(token), res.ID, resource, s.now().UnixMilli()).Scan(&valid)
	})
	return res, err == nil
}

// ---- client registration ----

func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return isLoopback(u.Hostname())
	}
	return false
}

func isLoopback(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata", "error_description": "body must be JSON"})
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 || slices.ContainsFunc(in.RedirectURIs, func(u string) bool { return !validRedirect(u) }) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_redirect_uri", "error_description": "redirect_uris must be 1 to 10 https or localhost URLs"})
		return
	}
	name := strings.TrimSpace(in.ClientName)
	if name == "" {
		name = "Unnamed client"
	}
	if len(name) > 100 {
		name = name[:100]
	}
	method := in.AuthMethod
	if method == "" {
		method = "none"
	}
	if method != "none" && method != "client_secret_post" && method != "client_secret_basic" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata", "error_description": "token_endpoint_auth_method must be none, client_secret_post or client_secret_basic"})
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	defer tx.Rollback()
	now := s.now()
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM oauth_clients WHERE created_ms <= ? AND NOT EXISTS (SELECT 1 FROM oauth_grants WHERE client_id = oauth_clients.id)`, now.Add(-registrationTTL).UnixMilli()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	var n, recent int
	if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*), COALESCE(SUM(created_ms > ?), 0) FROM oauth_clients`, now.Add(-time.Minute).UnixMilli()).Scan(&n, &recent); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	if recent >= registrationBurst {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "temporarily_unavailable"})
		return
	}
	if n >= maxClients {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata", "error_description": "too many registered clients"})
		return
	}
	id := random("rc_", 18)
	secret, secretHash := "", ""
	if method != "none" {
		secret = random("rcs_", 32)
		secretHash = hash(secret)
	}
	uris, _ := json.Marshal(in.RedirectURIs)
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO oauth_clients (id, secret_hash, name, redirect_uris, created_ms) VALUES (?, ?, ?, ?, ?)`,
		id, secretHash, name, string(uris), now.UnixMilli()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	if err := tx.Commit(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	out := map[string]any{
		"client_id": id, "client_name": name, "redirect_uris": in.RedirectURIs, "client_id_issued_at": now.Unix(),
		"token_endpoint_auth_method": method, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	}
	if secret != "" {
		out["client_secret"], out["client_secret_expires_at"] = secret, 0
	}
	writeJSON(w, http.StatusCreated, out)
}

func isMetadataURL(id string, insecure bool) bool {
	u, err := url.Parse(id)
	if err != nil || u.Host == "" || u.Path == "" || u.Path == "/" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (insecure && u.Scheme == "http")
}

func (s *Server) client(r *http.Request, id string) (client, error) {
	if isMetadataURL(id, s.cfg.AllowInsecure) {
		return s.metadataClient(r, id)
	}
	var c client
	var uris string
	err := s.db.QueryRowContext(r.Context(), `SELECT id, name, redirect_uris, secret_hash FROM oauth_clients WHERE id = ? AND (created_ms > ? OR EXISTS (SELECT 1 FROM oauth_grants WHERE client_id = oauth_clients.id))`, id, s.now().Add(-registrationTTL).UnixMilli()).Scan(&c.ID, &c.Name, &uris, &c.secretHash)
	if err != nil {
		return client{}, errors.New("unknown client_id")
	}
	_ = json.Unmarshal([]byte(uris), &c.RedirectURIs)
	return c, nil
}

// metadataClient fetches a Client ID Metadata Document: the client_id is the URL of its own description.
func (s *Server) metadataClient(r *http.Request, id string) (client, error) {
	s.mu.Lock()
	s.gcLocked()
	e, ok := s.cimd[id]
	s.mu.Unlock()
	if ok && s.now().Sub(e.fetched) < cimdTTL {
		return e.c, nil
	}
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, id, nil)
	req.Header.Set("Accept", "application/json")
	res, err := s.fetch.Do(req)
	if err != nil {
		return client{}, fmt.Errorf("cannot fetch client metadata: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return client{}, fmt.Errorf("client metadata returned HTTP %d", res.StatusCode)
	}
	var c client
	if err := json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&c); err != nil {
		return client{}, errors.New("client metadata is not JSON")
	}
	if c.ID != id {
		return client{}, errors.New("client metadata client_id does not match its URL")
	}
	if len(c.RedirectURIs) == 0 || slices.ContainsFunc(c.RedirectURIs, func(u string) bool { return !validRedirect(u) }) {
		return client{}, errors.New("client metadata redirect_uris must be https or localhost URLs")
	}
	if c.Name == "" {
		u, _ := url.Parse(id)
		c.Name = u.Host
	}
	if len(c.Name) > 100 {
		c.Name = c.Name[:100]
	}
	s.mu.Lock()
	s.gcLocked()
	if len(s.cimd) >= maxCIMD {
		oldest := ""
		for key, entry := range s.cimd {
			if oldest == "" || entry.fetched.Before(s.cimd[oldest].fetched) {
				oldest = key
			}
		}
		delete(s.cimd, oldest)
	}
	s.cimd[id] = cimdEntry{c: c, fetched: s.now()}
	s.mu.Unlock()
	return c, nil
}

// ---- authorization ----

var humanCode = regexp.MustCompile(`.{3}`)

func newHumanCode() string {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return strings.Join(humanCode.FindAllString(string(b), -1), "-")
}

func (s *Server) gcLocked() {
	now := s.now()
	for id, r := range s.reqs {
		if now.After(r.Expires) {
			delete(s.reqs, id)
		}
	}
	for id, entry := range s.cimd {
		if !now.Before(entry.fetched.Add(cimdTTL)) {
			delete(s.cimd, id)
		}
	}
	for h, c := range s.codes {
		if now.After(c.expires) {
			delete(s.codes, h)
		}
	}
}

func errorRedirect(redirectURI, state, iss, code, desc string) string {
	u, _ := url.Parse(redirectURI)
	q := u.Query()
	q.Set("error", code)
	if desc != "" {
		q.Set("error_description", desc)
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", iss)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	iss := s.Issuer(r)
	c, err := s.client(r, q.Get("client_id"))
	if err != nil {
		s.page(w, http.StatusBadRequest, pageData{Title: "Cannot connect", Error: err.Error()})
		return
	}
	redirect := q.Get("redirect_uri")
	if redirect == "" && len(c.RedirectURIs) == 1 {
		redirect = c.RedirectURIs[0]
	}
	if !slices.Contains(c.RedirectURIs, redirect) {
		// Never redirect to an address the client did not register.
		s.page(w, http.StatusBadRequest, pageData{Title: "Cannot connect", Error: "redirect_uri is not registered for this client"})
		return
	}
	state := q.Get("state")
	fail := func(code, desc string) {
		http.Redirect(w, r, errorRedirect(redirect, state, iss, code, desc), http.StatusFound)
	}
	if q.Get("response_type") != "code" {
		fail("unsupported_response_type", "response_type must be code")
		return
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		fail("invalid_request", "PKCE with code_challenge_method S256 is required")
		return
	}
	resource := s.Resource(r)
	if res := strings.TrimRight(q.Get("resource"), "/"); res != "" && res != resource && res != iss {
		fail("invalid_target", "resource must be "+resource)
		return
	}
	u, _ := url.Parse(redirect)
	now := s.now()
	req := &Request{
		ID: random("ar_", 18), Code: newHumanCode(), ClientID: c.ID, ClientName: c.Name, RedirectHost: u.Host, Localhost: isLoopback(u.Hostname()),
		Created: now, Expires: now.Add(requestTTL), Status: "pending",
		redirectURI: redirect, state: state, challenge: q.Get("code_challenge"), resource: resource, issuer: iss, csrf: random("", 18),
	}
	s.mu.Lock()
	s.gcLocked()
	s.reqs[req.ID] = req
	s.mu.Unlock()
	s.hub.Poke()
	// A stable address, so reloading or auto-refreshing never opens another request.
	http.Redirect(w, r, "/oauth/authorize/continue?request="+req.ID, http.StatusSeeOther)
}

// approveForm asks for the owner token; it does not refresh, so typing is never interrupted.
func (s *Server) approveForm(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	req := s.reqs[r.URL.Query().Get("request")]
	var snapshot Request
	if req != nil {
		snapshot = *req
	}
	s.mu.Unlock()
	if req == nil || snapshot.Status != "pending" || s.now().After(snapshot.Expires) {
		s.continueAuth(w, r)
		return
	}
	s.consentPage(w, http.StatusOK, &snapshot, "")
}

// Pending lists authorizations waiting for the owner.
func (s *Server) Pending() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	var out []Request
	for _, r := range s.reqs {
		if r.Status == "pending" {
			out = append(out, *r)
		}
	}
	slices.SortFunc(out, func(a, b Request) int { return a.Created.Compare(b.Created) })
	return out
}

// Approve lets the request's client act as a resident: an existing one (resident) or a new one (name).
func (s *Server) Approve(id, resident, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	req := s.reqs[id]
	if req == nil || req.Status != "pending" || s.now().After(req.Expires) {
		return &hub.Error{Code: "not_found", Message: "no pending connection " + id}
	}
	var res hub.Resident
	var err error
	if resident == "" {
		if name == "" {
			name = req.ClientName
		}
		res, _, err = s.hub.AddResident(hub.ResidentInput{Name: name, Kind: "oauth"})
	} else {
		res, err = s.hub.Resident(resident)
	}
	if err != nil {
		return err
	}
	grant := random("gr_", 12)
	created := s.now().UnixMilli()
	if err := s.hub.WithLiveResident(res, func() error {
		_, err := s.db.Exec(`INSERT INTO oauth_grants (id, client_id, client_name, redirect_host, resident, resource, created_ms) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			grant, req.ClientID, req.ClientName, req.RedirectHost, res.ID, req.resource, created)
		return err
	}); err != nil {
		if resident == "" {
			if cleanupErr := s.hub.RemoveLiveResident(res); cleanupErr != nil && !hub.IsCode(cleanupErr, "not_found") {
				return errors.Join(err, fmt.Errorf("remove new resident: %w", cleanupErr))
			}
		}
		return err
	}
	// The browser may continue long after an approval made in Herdr or the CLI.
	req.Status, req.grant, req.Expires = "approved", grant, s.now().Add(requestTTL)
	s.hub.Poke()
	return nil
}

// targetLocked returns where the browser goes next, issuing the code on the first approved visit.
func (s *Server) targetLocked(req *Request) string {
	if req.Status != "approved" || req.redirect != "" {
		return req.redirect
	}
	code := random("rac_", 24)
	s.codes[hash(code)] = &authCode{grant: req.grant, clientID: req.ClientID, redirectURI: req.redirectURI, challenge: req.challenge, resource: req.resource, expires: s.now().Add(codeTTL)}
	u, _ := url.Parse(req.redirectURI)
	q := u.Query()
	q.Set("code", code)
	if req.state != "" {
		q.Set("state", req.state)
	}
	q.Set("iss", req.issuer)
	u.RawQuery = q.Encode()
	req.redirect = u.String()
	return req.redirect
}

func (s *Server) Deny(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	req := s.reqs[id]
	if req == nil || req.Status != "pending" {
		return &hub.Error{Code: "not_found", Message: "no pending connection " + id}
	}
	req.Status = "denied"
	req.redirect = errorRedirect(req.redirectURI, req.state, req.issuer, "access_denied", "the owner declined")
	s.hub.Poke()
	return nil
}

func (s *Server) consent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := r.ParseForm(); err != nil {
		s.page(w, http.StatusBadRequest, pageData{Title: "Cannot connect", Error: "bad form"})
		return
	}
	id := r.PostForm.Get("request")
	s.mu.Lock()
	req := s.reqs[id]
	var snapshot Request
	if req != nil {
		snapshot = *req
	}
	s.mu.Unlock()
	if req == nil || subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(snapshot.csrf)) != 1 {
		s.page(w, http.StatusBadRequest, pageData{Title: "Cannot connect", Error: "this request expired; start again from the app"})
		return
	}
	if snapshot.Status != "pending" {
		s.continueAuth(w, r)
		return
	}
	if r.PostForm.Get("action") == "deny" {
		_ = s.Deny(id)
		s.redirectFor(w, r, id)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("owner_token")), []byte(s.cfg.OwnerToken)) != 1 || s.cfg.OwnerToken == "" {
		s.mu.Lock()
		req.attempts++
		tooMany := req.attempts >= maxAttempts
		s.mu.Unlock()
		if tooMany {
			_ = s.Deny(id)
			s.redirectFor(w, r, id)
			return
		}
		s.consentPage(w, http.StatusUnauthorized, &snapshot, "That is not the owner token.")
		return
	}
	resident, name := r.PostForm.Get("resident"), ""
	if resident == "" || resident == "_new" {
		resident, name = "", strings.TrimSpace(r.PostForm.Get("name"))
	}
	if err := s.Approve(id, resident, name); err != nil {
		s.consentPage(w, http.StatusBadRequest, &snapshot, err.Error())
		return
	}
	s.redirectFor(w, r, id)
}

func (s *Server) redirectFor(w http.ResponseWriter, r *http.Request, id string) {
	s.mu.Lock()
	req := s.reqs[id]
	target := ""
	if req != nil && !s.now().After(req.Expires) {
		target = s.targetLocked(req)
	}
	s.mu.Unlock()
	if target == "" {
		s.page(w, http.StatusBadRequest, pageData{Title: "Cannot connect", Error: "this request expired; start again from the app"})
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// continueAuth finishes in the browser once the owner decided elsewhere (Herdr, CLI).
func (s *Server) continueAuth(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("request")
	if id == "" {
		id = r.PostFormValue("request")
	}
	s.mu.Lock()
	req := s.reqs[id]
	var snapshot Request
	if req != nil {
		snapshot = *req
	}
	s.mu.Unlock()
	switch {
	case req == nil || s.now().After(snapshot.Expires):
		s.page(w, http.StatusBadRequest, pageData{Title: "Cannot connect", Error: "this request expired; start again from the app"})
	case snapshot.Status == "pending":
		s.page(w, http.StatusOK, pageData{Title: "Waiting for the owner", Refresh: true, Request: &snapshot,
			Info: "Approve this connection in Herdr or with ravens connect approve. This page continues by itself.", Waiting: true})
	default:
		s.redirectFor(w, r, id)
	}
}

// ---- tokens ----

type tokenError struct {
	status      int
	code, desc  string
	revokeGrant string
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	f := r.PostForm
	clientID, secret, basic := r.BasicAuth()
	if !basic {
		clientID, secret = f.Get("client_id"), f.Get("client_secret")
	} else {
		clientID, _ = url.QueryUnescape(clientID)
		secret, _ = url.QueryUnescape(secret)
	}
	c, err := s.client(r, clientID)
	if err != nil || (c.secretHash != "" && subtle.ConstantTimeCompare([]byte(hash(secret)), []byte(c.secretHash)) != 1) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	var grant string
	var terr *tokenError
	switch f.Get("grant_type") {
	case "authorization_code":
		grant, terr = s.exchangeCode(r, c, f)
	case "refresh_token":
		grant, terr = s.refresh(r, c, f)
	default:
		terr = &tokenError{status: http.StatusBadRequest, code: "unsupported_grant_type"}
	}
	if terr != nil {
		if terr.revokeGrant != "" {
			s.Revoke(terr.revokeGrant)
		}
		writeJSON(w, terr.status, map[string]string{"error": terr.code, "error_description": terr.desc})
		return
	}
	access, refreshTok := random("rat_", 32), random("rrt_", 32)
	now := s.now()
	_, err1 := s.db.Exec(`INSERT INTO oauth_tokens (hash, grant_id, kind, expires_ms) VALUES (?, ?, 'access', ?)`, hash(access), grant, now.Add(accessTTL).UnixMilli())
	_, err2 := s.db.Exec(`INSERT INTO oauth_tokens (hash, grant_id, kind, expires_ms) VALUES (?, ?, 'refresh', ?)`, hash(refreshTok), grant, now.Add(refreshTTL).UnixMilli())
	if err := errors.Join(err1, err2); err != nil {
		s.log.Error("store tokens", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()), "refresh_token": refreshTok, "scope": Scope,
	})
}

var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

func (s *Server) exchangeCode(r *http.Request, c client, f url.Values) (string, *tokenError) {
	h := hash(f.Get("code"))
	s.mu.Lock()
	defer s.mu.Unlock()
	invalid := &tokenError{status: http.StatusBadRequest, code: "invalid_grant", desc: "the code is invalid, expired or used"}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM oauth_spent_codes WHERE expires_ms <= ?`, s.now().UnixMilli()); err != nil {
		return "", &tokenError{status: http.StatusInternalServerError, code: "server_error"}
	}
	code := s.codes[h]
	if code == nil {
		var grant string
		err := s.db.QueryRowContext(r.Context(), `SELECT grant_id FROM oauth_spent_codes WHERE hash = ?`, h).Scan(&grant)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", &tokenError{status: http.StatusInternalServerError, code: "server_error"}
		}
		invalid.revokeGrant = grant
		return "", invalid
	}
	// Retain replay evidence for the lifetime of the refresh token issued from this code.
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO oauth_spent_codes (hash, grant_id, expires_ms) VALUES (?, ?, ?)`, h, code.grant, s.now().Add(refreshTTL).UnixMilli()); err != nil {
		return "", &tokenError{status: http.StatusInternalServerError, code: "server_error"}
	}
	delete(s.codes, h)
	if s.now().After(code.expires) || code.clientID != c.ID {
		return "", invalid
	}
	if ru := f.Get("redirect_uri"); ru != "" && ru != code.redirectURI {
		return "", &tokenError{status: http.StatusBadRequest, code: "invalid_grant", desc: "redirect_uri does not match"}
	}
	v := f.Get("code_verifier")
	sum := sha256.Sum256([]byte(v))
	if !verifierPattern.MatchString(v) || base64.RawURLEncoding.EncodeToString(sum[:]) != code.challenge {
		return "", &tokenError{status: http.StatusBadRequest, code: "invalid_grant", desc: "code_verifier does not match"}
	}
	if res := strings.TrimRight(f.Get("resource"), "/"); res != "" && res != code.resource && res+"/mcp" != code.resource {
		return "", &tokenError{status: http.StatusBadRequest, code: "invalid_target"}
	}
	return code.grant, nil
}

func (s *Server) refresh(r *http.Request, c client, f url.Values) (string, *tokenError) {
	var grant, clientID string
	var expires int64
	var used, revoked sql.NullInt64
	err := s.db.QueryRowContext(r.Context(), `SELECT t.grant_id, g.client_id, t.expires_ms, t.used_ms, g.revoked_ms FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id WHERE t.hash = ? AND t.kind = 'refresh'`,
		hash(f.Get("refresh_token"))).Scan(&grant, &clientID, &expires, &used, &revoked)
	invalid := &tokenError{status: http.StatusBadRequest, code: "invalid_grant", desc: "the refresh token is invalid, expired or used"}
	switch {
	case err != nil, revoked.Valid, clientID != c.ID:
		return "", invalid
	case used.Valid:
		// Refresh tokens rotate; seeing a used one again means it leaked.
		invalid.revokeGrant = grant
		return "", invalid
	case s.now().UnixMilli() >= expires:
		return "", invalid
	}
	res, err := s.db.Exec(`UPDATE oauth_tokens SET used_ms = ? WHERE hash = ? AND used_ms IS NULL`, s.now().UnixMilli(), hash(f.Get("refresh_token")))
	if n, _ := res.RowsAffected(); err != nil || n != 1 {
		invalid.revokeGrant = grant
		return "", invalid
	}
	return grant, nil
}

// ---- grants ----

type Grant struct {
	ID           string     `json:"id"`
	ClientID     string     `json:"clientId"`
	ClientName   string     `json:"clientName"`
	RedirectHost string     `json:"redirectHost"`
	Resident     string     `json:"resident"`
	Created      time.Time  `json:"created"`
	Revoked      *time.Time `json:"revoked,omitempty"`
}

func (s *Server) Grants() ([]Grant, error) {
	rows, err := s.db.Query(`SELECT id, client_id, client_name, redirect_host, resident, created_ms, revoked_ms FROM oauth_grants ORDER BY created_ms DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		var created int64
		var revoked sql.NullInt64
		if err := rows.Scan(&g.ID, &g.ClientID, &g.ClientName, &g.RedirectHost, &g.Resident, &created, &revoked); err != nil {
			return nil, err
		}
		g.Created = time.UnixMilli(created).UTC()
		if revoked.Valid {
			t := time.UnixMilli(revoked.Int64).UTC()
			g.Revoked = &t
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Revoke ends a grant: its access and refresh tokens stop working at once.
func (s *Server) Revoke(id string) bool {
	res, err := s.db.Exec(`UPDATE oauth_grants SET revoked_ms = ? WHERE id = ? AND revoked_ms IS NULL`, s.now().UnixMilli(), id)
	if err != nil {
		s.log.Error("revoke grant", "err", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}
