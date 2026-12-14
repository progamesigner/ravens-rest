package oauth

import (
	"html/template"
	"net/http"

	"github.com/progamesigner/ravens-rest/internal/hub"
)

type pageData struct {
	Title     string
	Error     string
	Info      string
	Refresh   bool
	Waiting   bool
	Request   *Request
	CSRF      string
	Residents []hub.Resident
}

var pageTemplate = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="3">{{end}}
<title>{{.Title}} · Raven's Rest</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;max-width:34rem;margin:3rem auto;padding:0 1rem;color:#1d1d1f;background:#f6f5f2}
h1{font-size:1.3rem}.box{background:#fff;border:1px solid #ddd;border-radius:10px;padding:1rem 1.2rem;margin:1rem 0}
.code{font:600 1.4rem ui-monospace,monospace;letter-spacing:.1em}.warn{color:#9a4b00}.err{color:#b00020}
label{display:block;margin:.6rem 0 .2rem}input,select{width:100%;padding:.45rem;font:inherit;box-sizing:border-box}
button{padding:.5rem 1.1rem;font:inherit;margin:.8rem .5rem 0 0;border-radius:6px;border:1px solid #888;background:#fff}
button.go{background:#1d1d1f;color:#fff;border-color:#1d1d1f}small{color:#666}
</style></head><body>
<h1>{{.Title}}</h1>
{{if .Error}}<p class="err">{{.Error}}</p>{{end}}
{{if .Info}}<p>{{.Info}}</p>{{end}}
{{with .Request}}
<div class="box">
<p><b>{{.ClientName}}</b> wants to act as one of your residents in Raven's Rest: read its inbox and report back to you.</p>
<p>After you decide, this browser goes to <b>{{.RedirectHost}}</b>.</p>
{{if .Localhost}}<p class="warn">That address is on this computer. Approve only if you just started this from an app here.</p>{{end}}
<p>Request code <span class="code">{{.Code}}</span><br><small>Raven's Rest in Herdr shows the same code.</small></p>
</div>
{{end}}
{{if and .Waiting .Request}}<p><a href="/oauth/authorize/approve?request={{.Request.ID}}">Approve here with the owner token</a></p>{{end}}
{{if and .Request .CSRF}}
<form method="post" action="/oauth/authorize">
<input type="hidden" name="request" value="{{.Request.ID}}"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label for="resident">Act as</label>
<select id="resident" name="resident">
<option value="_new">A new resident</option>
{{range .Residents}}<option value="{{.ID}}">{{.Name}} ({{.ID}})</option>{{end}}
</select>
<label for="name">Name of the new resident</label>
<input id="name" name="name" value="{{.Request.ClientName}}" maxlength="60">
<label for="owner_token">Owner token</label>
<input id="owner_token" name="owner_token" type="password" autocomplete="current-password">
<small>From <code>ravens owner-token</code>. Or approve it in Herdr or the CLI and <a href="/oauth/authorize/continue?request={{.Request.ID}}">wait for it here</a>.</small><br>
<button class="go" name="action" value="approve">Approve</button><button name="action" value="deny">Deny</button>
</form>
{{end}}
</body></html>`))

func (s *Server) page(w http.ResponseWriter, status int, d pageData) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	if err := pageTemplate.Execute(w, d); err != nil {
		s.log.Error("render page", "err", err)
	}
}

func (s *Server) consentPage(w http.ResponseWriter, status int, req *Request, errMsg string) {
	s.page(w, status, pageData{Title: "Connect " + req.ClientName, Error: errMsg, Request: req, CSRF: req.csrf, Residents: s.hub.Residents()})
}
