package server_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/progamesigner/ravens-rest/internal/hub"
)

// noFollow sees redirects instead of following them, like a browser handing off to an app.
var noFollow = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type pkce struct{ verifier, challenge string }

func newPKCE() pkce {
	v := strings.Repeat("v", 10) + base64.RawURLEncoding.EncodeToString([]byte(secretString()))
	sum := sha256.Sum256([]byte(v))
	return pkce{v, base64.RawURLEncoding.EncodeToString(sum[:])}
}

var counter int

func secretString() string {
	counter++
	return "verifier-material-" + strings.Repeat("x", 30) + string(rune('a'+counter%26))
}

func getJSON(t *testing.T, u string) (int, map[string]any) {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func postForm(t *testing.T, client *http.Client, u string, form url.Values) (*http.Response, map[string]any) {
	t.Helper()
	res, err := client.PostForm(u, form)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func register(t *testing.T, h *harness, redirect string) string {
	t.Helper()
	res, err := http.Post(h.PublicURL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"ChatGPT","redirect_uris":["`+redirect+`"]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != 201 {
		t.Fatal(res.StatusCode, out)
	}
	return out["client_id"].(string)
}

// authorize opens the consent page and returns the request id and csrf from its form.
func authorize(t *testing.T, h *harness, clientID, redirect string, p pkce, extra url.Values) (string, string) {
	t.Helper()
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "code_challenge": {p.challenge},
		"code_challenge_method": {"S256"}, "state": {"st-1"}, "resource": {h.PublicURL + "/mcp"}, "scope": {"ravens"}}
	for k, v := range extra {
		q[k] = v
	}
	res, err := noFollow.Get(h.PublicURL + "/oauth/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	wait, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusSeeOther || wait.Path != "/oauth/authorize/continue" {
		t.Fatalf("authorize: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	res, err = noFollow.Get(h.PublicURL + "/oauth/authorize/approve?" + wait.RawQuery)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := new(strings.Builder)
	_, _ = bufCopy(buf, res)
	if res.StatusCode != 200 {
		t.Fatalf("owner token form: %d %s", res.StatusCode, buf.String())
	}
	if res.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatal("consent page must not be framable")
	}
	return field(buf.String(), "request"), field(buf.String(), "csrf")
}

func bufCopy(b *strings.Builder, res *http.Response) (int64, error) {
	raw := make([]byte, 64*1024)
	n, _ := res.Body.Read(raw)
	total := n
	for n > 0 {
		b.Write(raw[:n])
		n, _ = res.Body.Read(raw)
		total += n
	}
	return int64(total), nil
}

func field(page, name string) string {
	marker := `name="` + name + `" value="`
	i := strings.Index(page, marker)
	if i < 0 {
		return ""
	}
	rest := page[i+len(marker):]
	return rest[:strings.Index(rest, `"`)]
}

func approveInBrowser(t *testing.T, h *harness, request, csrf string, form url.Values) *url.URL {
	t.Helper()
	f := url.Values{"request": {request}, "csrf": {csrf}, "action": {"approve"}, "owner_token": {h.OwnerToken}, "resident": {"_new"}, "name": {"ChatGPT"}}
	for k, v := range form {
		f[k] = v
	}
	res, _ := postForm(t, noFollow, h.PublicURL+"/oauth/authorize", f)
	if res.StatusCode != 302 {
		t.Fatalf("approve: %d", res.StatusCode)
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	return loc
}

func exchange(t *testing.T, h *harness, form url.Values) (int, map[string]any) {
	t.Helper()
	res, out := postForm(t, http.DefaultClient, h.PublicURL+"/oauth/token", form)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("token responses must not be cached")
	}
	return res.StatusCode, out
}

func TestOAuthDiscovery(t *testing.T) {
	h := start(t)
	r := h.rpc("", "tools/list", nil)
	www := r.Header.Get("WWW-Authenticate")
	want := `resource_metadata="` + h.PublicURL + `/.well-known/oauth-protected-resource/mcp"`
	if r.Status != 401 || !strings.Contains(www, want) || !strings.Contains(www, `scope="ravens"`) {
		t.Fatal(www)
	}
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		_, prm := getJSON(t, h.PublicURL+path)
		if prm["resource"] != h.PublicURL+"/mcp" || prm["authorization_servers"].([]any)[0] != h.PublicURL {
			t.Fatal(path, prm)
		}
	}
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		_, as := getJSON(t, h.PublicURL+path)
		if as["issuer"] != h.PublicURL || as["code_challenge_methods_supported"].([]any)[0] != "S256" ||
			as["client_id_metadata_document_supported"] != true || as["authorization_response_iss_parameter_supported"] != true {
			t.Fatal(path, as)
		}
	}
	req, _ := http.NewRequest("GET", h.PublicURL+"/.well-known/oauth-authorization-server", nil)
	req.Host = "ravens.example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	res, _ := http.DefaultClient.Do(req)
	var as map[string]any
	_ = json.NewDecoder(res.Body).Decode(&as)
	res.Body.Close()
	if as["issuer"] != "https://ravens.example.com" {
		t.Fatal("issuer must follow the tunnel's host and scheme", as["issuer"])
	}
	// Some tunnels (localhost.run) terminate TLS without X-Forwarded-Proto: a public host is still https.
	req, _ = http.NewRequest("GET", h.PublicURL+"/.well-known/oauth-authorization-server", nil)
	req.Host = "abc.lhr.life"
	res, _ = http.DefaultClient.Do(req)
	_ = json.NewDecoder(res.Body).Decode(&as)
	res.Body.Close()
	if as["issuer"] != "https://abc.lhr.life" {
		t.Fatal("a public host without X-Forwarded-Proto must be https", as["issuer"])
	}
}

func TestOAuthFullFlowWithDynamicRegistration(t *testing.T) {
	h := start(t)
	const redirect = "https://chatgpt.example/connector/oauth/callback"
	clientID := register(t, h, redirect)
	p := newPKCE()
	request, csrf := authorize(t, h, clientID, redirect, p, nil)

	_, state := h.owner("GET", "/api/state", nil)
	needs := state["needsYou"].([]any)
	if len(needs) != 1 || needs[0].(map[string]any)["kind"] != "connect" || needs[0].(map[string]any)["id"] != request {
		t.Fatal("pending connection must show in needsYou", needs)
	}

	bad := url.Values{"request": {request}, "csrf": {csrf}, "action": {"approve"}, "owner_token": {"ro_wrong"}}
	if res, _ := postForm(t, noFollow, h.PublicURL+"/oauth/authorize", bad); res.StatusCode != 401 {
		t.Fatal("wrong owner token must be refused", res.StatusCode)
	}
	loc := approveInBrowser(t, h, request, csrf, nil)
	if loc.Scheme+"://"+loc.Host+loc.Path != redirect || loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != h.PublicURL {
		t.Fatal(loc)
	}
	code := loc.Query().Get("code")

	base := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code}, "redirect_uri": {redirect}, "resource": {h.PublicURL + "/mcp"}}
	wrong := url.Values{}
	for k, v := range base {
		wrong[k] = v
	}
	wrong.Set("code_verifier", newPKCE().verifier)
	if s, out := exchange(t, h, wrong); s != 400 || out["error"] != "invalid_grant" {
		t.Fatal("wrong verifier", s, out)
	}
	// The failed attempt spent the code: a code is single use.
	base.Set("code_verifier", p.verifier)
	if s, _ := exchange(t, h, base); s != 400 {
		t.Fatal("a spent code must not work", s)
	}
}

func TestOAuthTokensActAsTheChosenResident(t *testing.T) {
	h := start(t)
	const redirect = "http://127.0.0.1:33418/callback"
	clientID := register(t, h, redirect)
	p := newPKCE()
	request, csrf := authorize(t, h, clientID, redirect, p, nil)
	loc := approveInBrowser(t, h, request, csrf, url.Values{"name": {"dots"}})
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {loc.Query().Get("code")}, "redirect_uri": {redirect}, "code_verifier": {p.verifier}}
	s, tok := exchange(t, h, form)
	if s != 200 || tok["token_type"] != "Bearer" || tok["scope"] != "ravens" {
		t.Fatal(s, tok)
	}
	access, refresh := tok["access_token"].(string), tok["refresh_token"].(string)

	if who := structured(h.tool(access, "whoami", map[string]any{})); who["id"] != h.residentID("dots") || who["kind"] != "oauth" {
		t.Fatal(who)
	}
	if s, _ := exchange(t, h, form); s != 400 {
		t.Fatal("code replay must fail")
	}
	if r := h.rpc(access, "tools/list", nil); r.Status != 401 {
		t.Fatal("code replay must revoke what the code issued", r.Status)
	}

	// Fresh grant to test refresh rotation.
	p2 := newPKCE()
	request, csrf = authorize(t, h, clientID, redirect, p2, nil)
	loc = approveInBrowser(t, h, request, csrf, url.Values{"resident": {h.residentID("dots")}})
	_, tok = exchange(t, h, url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {loc.Query().Get("code")}, "redirect_uri": {redirect}, "code_verifier": {p2.verifier}})
	refresh = tok["refresh_token"].(string)
	s, next := exchange(t, h, url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {refresh}})
	if s != 200 || next["refresh_token"] == refresh {
		t.Fatal("refresh must rotate", s, next)
	}
	if who := structured(h.tool(next["access_token"].(string), "whoami", map[string]any{})); who["id"] != h.residentID("dots") {
		t.Fatal(who)
	}
	if s, _ := exchange(t, h, url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {refresh}}); s != 400 {
		t.Fatal("a used refresh token must fail")
	}
	if r := h.rpc(next["access_token"].(string), "tools/list", nil); r.Status != 401 {
		t.Fatal("refresh token reuse must revoke the grant")
	}
	_, conns := h.owner("GET", "/api/connections", nil)
	if gs := conns["grants"].([]any); len(gs) != 2 {
		t.Fatal(gs)
	}
}

func TestOAuthAudienceIsBound(t *testing.T) {
	h := start(t)
	const redirect = "https://app.example/cb"
	clientID := register(t, h, redirect)
	p := newPKCE()
	request, csrf := authorize(t, h, clientID, redirect, p, nil)
	loc := approveInBrowser(t, h, request, csrf, nil)
	_, tok := exchange(t, h, url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {loc.Query().Get("code")}, "redirect_uri": {redirect}, "code_verifier": {p.verifier}})
	access := tok["access_token"].(string)
	// The same token presented to the server under another name (another resource) must fail.
	req, _ := http.NewRequest("POST", h.mcpURL(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Host = "other.example.com"
	req.Header.Set("Authorization", "Bearer "+access)
	res, _ := http.DefaultClient.Do(req)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatal("token used for another resource must fail", res.StatusCode)
	}
	if r := h.rpc(access, "ping", nil); r.Status != 200 {
		t.Fatal(r.Status)
	}
	grant := firstGrant(t, h)
	if s, _ := h.owner("DELETE", "/api/connections/"+grant, nil); s != 200 {
		t.Fatal(s)
	}
	if r := h.rpc(access, "ping", nil); r.Status != 401 {
		t.Fatal("revoked grant must stop working")
	}
}

func firstGrant(t *testing.T, h *harness) string {
	_, conns := h.owner("GET", "/api/connections", nil)
	return conns["grants"].([]any)[0].(map[string]any)["id"].(string)
}

func TestOAuthAuthorizeRefusals(t *testing.T) {
	h := start(t)
	const redirect = "https://app.example/cb"
	clientID := register(t, h, redirect)
	p := newPKCE()
	get := func(q url.Values) *http.Response {
		res, err := noFollow.Get(h.PublicURL + "/oauth/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	base := func() url.Values {
		return url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "code_challenge": {p.challenge}, "code_challenge_method": {"S256"}, "state": {"s"}}
	}
	q := base()
	q.Set("redirect_uri", "https://evil.example/cb")
	if res := get(q); res.StatusCode != 400 || res.Header.Get("Location") != "" {
		t.Fatal("unregistered redirect must not redirect", res.StatusCode)
	}
	q = base()
	q.Set("client_id", "rc_unknown")
	if res := get(q); res.StatusCode != 400 {
		t.Fatal("unknown client", res.StatusCode)
	}
	for name, mutate := range map[string]func(url.Values){
		"plain PKCE":     func(q url.Values) { q.Set("code_challenge_method", "plain") },
		"no PKCE":        func(q url.Values) { q.Del("code_challenge") },
		"token flow":     func(q url.Values) { q.Set("response_type", "token") },
		"other resource": func(q url.Values) { q.Set("resource", "https://elsewhere.example/mcp") },
	} {
		q := base()
		mutate(q)
		res := get(q)
		loc, _ := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != 302 || loc.Query().Get("error") == "" || loc.Query().Get("state") != "s" || loc.Query().Get("iss") != h.PublicURL {
			t.Errorf("%s: %d %s", name, res.StatusCode, loc)
		}
	}
	for _, bad := range []string{`{"redirect_uris":["http://example.com/cb"]}`, `{"redirect_uris":["myapp://cb"]}`, `{"redirect_uris":[]}`} {
		res, _ := http.Post(h.PublicURL+"/oauth/register", "application/json", strings.NewReader(bad))
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Errorf("%s registered", bad)
		}
	}
}

func TestOAuthClientIDMetadataDocumentAndApprovalInHerdr(t *testing.T) {
	h := start(t)
	const redirect = "https://claude.example/api/mcp/auth_callback"
	var docURL string
	doc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": docURL, "client_name": "Claude", "redirect_uris": []string{redirect}})
	}))
	defer doc.Close()
	docURL = doc.URL + "/oauth/client.json"
	p := newPKCE()
	request, _ := authorize(t, h, docURL, redirect, p, nil)

	addResident(t, h, "claude", &hub.Wake{Type: "none"})
	if s, out := h.owner("POST", "/api/connections/requests/"+request+"/approve", map[string]any{"resident": h.residentID("claude")}); s != 200 {
		t.Fatal(s, out)
	}
	res, err := noFollow.Get(h.PublicURL + "/oauth/authorize/continue?request=" + request)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	loc, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != 302 || loc.Query().Get("code") == "" {
		t.Fatal(res.StatusCode, loc)
	}
	_, tok := exchange(t, h, url.Values{"grant_type": {"authorization_code"}, "client_id": {docURL}, "code": {loc.Query().Get("code")}, "redirect_uri": {redirect}, "code_verifier": {p.verifier}})
	if who := structured(h.tool(tok["access_token"].(string), "whoami", map[string]any{})); who["id"] != h.residentID("claude") {
		t.Fatal(who)
	}

	// A document whose client_id is not its own URL is refused.
	liar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "https://someone-else.example/client.json", "redirect_uris": []string{redirect}})
	}))
	defer liar.Close()
	q := url.Values{"response_type": {"code"}, "client_id": {liar.URL + "/client.json"}, "redirect_uri": {redirect}, "code_challenge": {p.challenge}, "code_challenge_method": {"S256"}}
	res, _ = noFollow.Get(h.PublicURL + "/oauth/authorize?" + q.Encode())
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatal("mismatched client metadata must be refused", res.StatusCode)
	}
}

func TestOAuthDenyAndTooManyOwnerTokenGuesses(t *testing.T) {
	h := start(t)
	const redirect = "https://app.example/cb"
	clientID := register(t, h, redirect)
	request, csrf := authorize(t, h, clientID, redirect, newPKCE(), nil)
	res, _ := postForm(t, noFollow, h.PublicURL+"/oauth/authorize", url.Values{"request": {request}, "csrf": {csrf}, "action": {"deny"}})
	loc, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != 302 || loc.Query().Get("error") != "access_denied" {
		t.Fatal(res.StatusCode, loc)
	}

	request, csrf = authorize(t, h, clientID, redirect, newPKCE(), nil)
	for i := 0; i < 4; i++ {
		postForm(t, noFollow, h.PublicURL+"/oauth/authorize", url.Values{"request": {request}, "csrf": {csrf}, "action": {"approve"}, "owner_token": {"guess"}})
	}
	res, _ = postForm(t, noFollow, h.PublicURL+"/oauth/authorize", url.Values{"request": {request}, "csrf": {csrf}, "action": {"approve"}, "owner_token": {"guess"}})
	loc, _ = url.Parse(res.Header.Get("Location"))
	if res.StatusCode != 302 || loc.Query().Get("error") != "access_denied" {
		t.Fatal("five wrong guesses must deny the request", res.StatusCode, loc)
	}
	res, _ = postForm(t, noFollow, h.PublicURL+"/oauth/authorize", url.Values{"request": {request}, "csrf": {"forged"}, "action": {"approve"}, "owner_token": {h.OwnerToken}})
	if res.StatusCode != 400 {
		t.Fatal("bad csrf must be refused", res.StatusCode)
	}
}

func TestConfidentialClientNeedsItsSecret(t *testing.T) {
	h := start(t)
	const redirect = "https://app.example/cb"
	res, _ := http.Post(h.PublicURL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"Gemini","redirect_uris":["`+redirect+`"],"token_endpoint_auth_method":"client_secret_basic"}`))
	var reg map[string]any
	_ = json.NewDecoder(res.Body).Decode(&reg)
	res.Body.Close()
	clientID, clientSecret := reg["client_id"].(string), reg["client_secret"].(string)
	p := newPKCE()
	request, csrf := authorize(t, h, clientID, redirect, p, nil)
	loc := approveInBrowser(t, h, request, csrf, url.Values{"name": {"gemini"}})
	form := url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "redirect_uri": {redirect}, "code_verifier": {p.verifier}}
	req, _ := http.NewRequest("POST", h.PublicURL+"/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, "wrong")
	r1, _ := http.DefaultClient.Do(req)
	r1.Body.Close()
	if r1.StatusCode != 401 {
		t.Fatal("wrong client secret", r1.StatusCode)
	}
	req, _ = http.NewRequest("POST", h.PublicURL+"/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, clientSecret)
	r2, _ := http.DefaultClient.Do(req)
	r2.Body.Close()
	if r2.StatusCode != 200 {
		t.Fatal("right client secret", r2.StatusCode)
	}
}
