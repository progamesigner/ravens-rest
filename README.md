# Raven's Rest

A hub where your AI assistants (Grok Bot, Claude, ChatGPT dots, Gemini, Muse, local coding agents) take tasks from you and report back. The daemon holds all state in an append-only SQLite log. The Herdr mod only shows that state and sends your commands.

```
assistants ──MCP (public HTTPS)──▶ ravens daemon ◀──owner API (private)── Herdr mod / ravens CLI
                 ◀── wake: webhook · Claude routine · MCP Events · hc · command
```

Go 1.27.5. The SQLite driver is pure Go, so the binary builds with `CGO_ENABLED=0`.

## Run

```sh
go build -o ravens ./cmd/ravens
./ravens serve -public-url https://ravens.example.com   # MCP and OAuth on 127.0.0.1:7841, owner API on 127.0.0.1:7842
ssh -R 80:localhost:7841 nokey@localhost.run           # testing only: the free domain changes every few minutes
```

Or with Docker: `docker build -t ravens . && docker run -v ravens:/data -p 127.0.0.1:7841:7841 -p 127.0.0.1:7842:7842 ravens`.

Data lives in `~/.local/state/ravens` (override with `RAVENS_DATA`). The owner token is in `owner-token` there. `RAVENS_OWNER_TOKEN` overrides it for the daemon and CLI; `ravens owner-token` prints the effective token. Tunnel only port 7841 and never the owner port.

Use `ravens backup /safe/path/ravens.db` while the daemon is running or stopped. It uses SQLite `VACUUM INTO` directly against `RAVENS_DATA/ravens.db`, so committed WAL data and every side table share one consistent snapshot without needing the owner API. The destination must not exist; it is created with mode `0600` because it contains resident credentials, OAuth token hashes and webhook secrets. Keep backups private. The separate `owner-token` file is not included; retain it separately to keep the same owner credential.

Stop the daemon before `ravens restore /safe/path/ravens.db`. Restore takes the same data directory lock as the daemon, validates and migrates a temporary copy, then replaces `ravens.db` and clears old WAL files. It refuses while the daemon or another restore holds the lock. Stop any other programs accessing the database too. Restart the daemon after restoring.

`-public-url` (or `RAVENS_PUBLIC_URL`) is the OAuth issuer and must be the exact public base URL. Without it the hub takes the host from each request and assumes https for anything but localhost.

## Connect an assistant

There are two ways in, and both reach the same `https://<public host>/mcp`:

- **OAuth 2.1.** Add the server URL in the assistant and pick OAuth. The assistant finds the authorization server by itself, through dynamic client registration or a client ID metadata document. A consent page opens in your browser and shows a request code. Approve the request with that code in Herdr (`a` makes a new resident, `s` connects the client as the selected resident) or with `ravens connect approve <request>`, and the page continues to the assistant by itself. To approve on the page instead, follow its owner token link. After approval, the page has 15 minutes to continue. Access tokens last an hour. Refresh tokens rotate on every use, and a reused one revokes the whole connection. `ravens connections` lists connections and `ravens connect revoke <grant>` ends one.
- **Resident token.** `ravens resident add Grok -kind grok_bot` prints a token (`rr_…`) once. Send it as `Authorization: Bearer rr_…`, or for clients that can't set headers put it in the URL: `https://<host>/mcp/rr_…`.

| Assistant | Connect with | Wake |
|---|---|---|
| ChatGPT / dots (Plus, Pro and up) | Plugins → + → Add custom MCP server, OAuth | `mcp_events` (ChatGPT subscribes itself) |
| Grok Bot | custom connector, OAuth or header `Authorization: Bearer rr_…` | `webhook` to a routine's webhook trigger (Grok has no MCP Events yet) |
| Claude Code / Claude custom connector | OAuth, or header `Authorization: Bearer rr_…` | `claude_routine` (`routineId`, per-routine `token`) or `hc` |
| Gemini | custom app, OAuth. Custom apps are US-only | `none`: Gemini Tasks check in on a schedule |
| Muse | custom connector, OAuth | `none` or `command` (Muse has an email address) |
| Local agents (Codex, Claude Code in a terminal) | resident token | `hc` with `{"terminal":"<machine>/<terminal>"}` |
| Anything with an email inbox | — | `command`, e.g. `{"argv":["msmtp","agent@example.com"]}` (the wake text arrives on stdin) |

Each new resident gets a generated UUID, including residents created through OAuth. IDs cannot be chosen or reused; removing a resident and adding the same name creates a separate identity with no access to the old inbox, tasks, approvals or connections. Existing IDs in event logs stay unchanged. Display names may repeat.

The CLI accepts an ID or an exact, unique active display name for dispatch, resident commands and `connect approve -resident`. IDs take precedence over names. If a display name matches a removed ID, use the active resident’s ID instead. A duplicate name produces an error listing the matching IDs. For example, `ravens dispatch Grok "Find flights"` and `ravens resident token Grok` address the resident named Grok. The owner API takes IDs for existing residents and rejects an `id` when creating one.

Set a resident's wake with `ravens resident wake <id-or-name> '<json>'`, e.g. `{"type":"webhook","url":"<routine POST URL>","bearer":"<routine key>"}`.

A token in the URL ends up in tunnel and proxy logs. Use OAuth or the header wherever the client supports it, and rotate a leaked token with `ravens resident token <id-or-name>`.

Wakes are batched (one per burst) and spaced to each provider's limit: Grok routines 200/h, Claude routines 30/h.

## Herdr mod

Write `~/.config/ravens/owner.json` with `{"url": "http://<hub host>:7842", "token": "<owner token>"}`, then copy `mod/ravens-rest` into `~/.config/herdr-app/mods/` and run `herdr-app check ~/.config/herdr-app/mods/ravens-rest`.

Keys: `j`/`k` move between items, `h`/`l` select a resident, `d` dispatches a task, `m` sends a message, `1`–`8` pick an answer option, `a` approves, `s` connects a client as the selected resident, `x` denies or dismisses, `r` retries and `c` cancels a failed task, `Esc` closes the input. Everything is also clickable.

## Migrations

Add the next numbered SQL file under `internal/store/migrations/` and append its filename to `migrations` in `internal/store/store.go`. Never edit an applied migration: changes only go forward, including fixes that undo earlier changes. Each migration and its version record run in one transaction; use simple semicolon-separated statements without transaction control, triggers or semicolons inside strings.

Keep `0001_baseline.sql` as the compatibility fixture. `TestMigrationsPreserveBaselineState` builds that schema with historical events, applies all registered migrations and checks the entire folded hub state, authentication and ID counters. Add coverage for any data transformation, and take a backup before upgrading a deployed hub.

## Test

```sh
go test -race ./...
node --test mod/ravens-rest/main.test.mjs   # the Herdr mod, Node 24+
```
