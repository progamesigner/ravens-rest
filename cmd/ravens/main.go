// Command ravens runs the Raven's Rest hub, or talks to a running hub's owner API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/progamesigner/ravens-rest/internal/server"
	"github.com/progamesigner/ravens-rest/internal/store"
)

const usage = `usage:
  ravens serve [-public 127.0.0.1:7841] [-owner 127.0.0.1:7842] [-public-url https://ravens.example.com]
  ravens backup <file>
  ravens restore <file>
  ravens owner-token
  ravens state
  ravens resident add <name> [-kind grok_bot] [-wake '{"type":"webhook","url":"…","bearer":"…"}']
  ravens resident wake <id-or-name> '<wake json>'
  ravens resident token <id-or-name>
  ravens resident rm <id-or-name>
  ravens dispatch <id-or-name> <title> [-body text]
  ravens answer <Q-n> <answer>
  ravens decide <A-n> approve|deny
  ravens connections
  ravens connect approve <request> [-resident id-or-name | -name name]
  ravens connect deny <request>
  ravens connect revoke <grant>

Environment: RAVENS_DATA (default ~/.local/state/ravens), RAVENS_OWNER_URL (default http://127.0.0.1:7842),
RAVENS_OWNER_TOKEN, RAVENS_PUBLIC_URL, RAVENS_LOG_LEVEL (debug logs each MCP method).`

func dataDir() string {
	if d := os.Getenv("RAVENS_DATA"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "ravens")
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "ravens:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Println(usage)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "serve":
		return serve(rest)
	case "backup", "restore":
		if len(rest) != 1 {
			return fmt.Errorf("%s <file>", cmd)
		}
		if cmd == "backup" {
			return store.Backup(context.Background(), filepath.Join(dataDir(), "ravens.db"), rest[0])
		}
		return restore(context.Background(), dataDir(), rest[0])
	case "owner-token":
		t, err := ownerToken()
		if err == nil {
			fmt.Println(t)
		}
		return err
	case "state":
		return call("GET", "/api/state", nil)
	case "resident":
		return resident(rest)
	case "dispatch":
		fs := flag.NewFlagSet("dispatch", flag.ContinueOnError)
		body := fs.String("body", "", "task body")
		pos, err := parse(fs, rest, 2)
		if err != nil {
			return err
		}
		id, err := resolveResident(pos[0])
		if err != nil {
			return err
		}
		return call("POST", "/api/tasks", map[string]string{"to": id, "title": pos[1], "body": *body})
	case "answer":
		if len(rest) < 2 {
			return errors.New("answer <Q-n> <answer>")
		}
		return call("POST", "/api/questions/"+rest[0]+"/answer", map[string]string{"answer": strings.Join(rest[1:], " ")})
	case "decide":
		if len(rest) != 2 {
			return errors.New("decide <A-n> approve|deny")
		}
		return call("POST", "/api/approvals/"+rest[0]+"/decide", map[string]string{"decision": rest[1]})
	case "connections":
		return call("GET", "/api/connections", nil)
	case "connect":
		return connect(rest)
	}
	fmt.Println(usage)
	return nil
}

// parse reads flags given anywhere among the positional arguments.
func parse(fs *flag.FlagSet, args []string, want int) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) > 0 {
			pos = append(pos, args[0])
			args = args[1:]
		}
	}
	if len(pos) < want {
		return nil, fmt.Errorf("%s needs %d arguments", fs.Name(), want)
	}
	return pos, nil
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	public := fs.String("public", "127.0.0.1:7841", "address for MCP and OAuth; put this behind the tunnel")
	ownerAddr := fs.String("owner", "127.0.0.1:7842", "address for the owner API; keep it private")
	publicURL := fs.String("public-url", os.Getenv("RAVENS_PUBLIC_URL"), "public base URL, the OAuth issuer")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(env("RAVENS_LOG_LEVEL", "info"))); err != nil {
		return fmt.Errorf("RAVENS_LOG_LEVEL: %w", err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := server.Start(ctx, server.Config{DataDir: dataDir(), PublicAddr: *public, OwnerAddr: *ownerAddr, PublicURL: *publicURL, OwnerToken: os.Getenv("RAVENS_OWNER_TOKEN"), Log: log})
	if err != nil {
		return err
	}
	log.Info("ravens serving", "mcp", s.PublicURL+"/mcp", "owner", s.OwnerURL+"/api", "data", dataDir())
	<-ctx.Done()
	return s.Close()
}

func resident(args []string) error {
	if len(args) == 0 {
		return errors.New("resident add|wake|token|rm")
	}
	if args[0] != "add" && len(args) >= 2 {
		id, err := resolveResident(args[1])
		if err != nil {
			return err
		}
		args = append([]string(nil), args...)
		args[1] = id
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("resident add", flag.ContinueOnError)
		kind := fs.String("kind", "", "what the assistant is, e.g. grok_bot")
		wake := fs.String("wake", "", "wake config as JSON")
		pos, err := parse(fs, args[1:], 1)
		if err != nil {
			return err
		}
		in := map[string]any{"name": pos[0], "kind": *kind}
		if *wake != "" {
			var w any
			if err := json.Unmarshal([]byte(*wake), &w); err != nil {
				return fmt.Errorf("-wake: %w", err)
			}
			in["wake"] = w
		}
		return call("POST", "/api/residents", in)
	case "wake":
		if len(args) != 3 {
			return errors.New("resident wake <id-or-name> '<wake json>'")
		}
		var w any
		if err := json.Unmarshal([]byte(args[2]), &w); err != nil {
			return err
		}
		return call("PATCH", "/api/residents/"+args[1], map[string]any{"wake": w})
	case "token":
		if len(args) != 2 {
			return errors.New("resident token <id-or-name>")
		}
		return call("POST", "/api/residents/"+args[1]+"/token", nil)
	case "rm":
		if len(args) != 2 {
			return errors.New("resident rm <id-or-name>")
		}
		return call("DELETE", "/api/residents/"+args[1], nil)
	}
	return errors.New("resident add|wake|token|rm")
}

func connect(args []string) error {
	if len(args) < 2 {
		return errors.New("connect approve|deny|revoke <id>")
	}
	switch args[0] {
	case "approve":
		fs := flag.NewFlagSet("connect approve", flag.ContinueOnError)
		res := fs.String("resident", "", "act as this existing resident")
		name := fs.String("name", "", "name of a new resident (default: the client's name)")
		pos, err := parse(fs, args[1:], 1)
		if err != nil {
			return err
		}
		if *res != "" {
			id, err := resolveResident(*res)
			if err != nil {
				return err
			}
			*res = id
		}
		return call("POST", "/api/connections/requests/"+pos[0]+"/approve", map[string]string{"resident": *res, "name": *name})
	case "deny":
		return call("POST", "/api/connections/requests/"+args[1]+"/deny", nil)
	case "revoke":
		return call("DELETE", "/api/connections/"+args[1], nil)
	}
	return errors.New("connect approve|deny|revoke <id>")
}

func ownerToken() (string, error) {
	if token := os.Getenv("RAVENS_OWNER_TOKEN"); token != "" {
		return token, nil
	}
	return server.OwnerToken(dataDir())
}

func request(method, path string, in any) ([]byte, error) {
	token, err := ownerToken()
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if in != nil {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, env("RAVENS_OWNER_URL", "http://127.0.0.1:7842")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var pretty bytes.Buffer
	if json.Indent(&pretty, raw, "", "  ") == nil {
		raw = pretty.Bytes()
	}
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func call(method, path string, in any) error {
	raw, err := request(method, path, in)
	if err != nil {
		return err
	}
	if path == "/api/state" || path == "/api/connections" {
		stateRaw := raw
		if path != "/api/state" {
			stateRaw, err = request("GET", "/api/state", nil)
			if err != nil {
				return err
			}
		}
		var state struct {
			ResidentNames map[string]string `json:"residentNames"`
		}
		if err := json.Unmarshal(stateRaw, &state); err != nil {
			return err
		}
		var out any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&out); err != nil {
			return err
		}
		addResidentNames(out, state.ResidentNames)
		raw, err = json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
	}
	fmt.Println(strings.TrimSpace(string(raw)))
	return nil
}

func addResidentNames(value any, names map[string]string) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			addResidentNames(item, names)
		}
	case map[string]any:
		for _, field := range []string{"from", "to", "resident"} {
			if id, ok := v[field].(string); ok {
				if name, ok := names[id]; ok {
					v[field+"Name"] = name
				}
			}
		}
		for _, item := range v {
			addResidentNames(item, names)
		}
	}
}

func resolveResident(value string) (string, error) {
	raw, err := request("GET", "/api/state", nil)
	if err != nil {
		return "", err
	}
	var state struct {
		ResidentNames map[string]string `json:"residentNames"`
		Residents     []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"residents"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return "", err
	}
	var matches, available []string
	for _, r := range state.Residents {
		if r.ID == value {
			return r.ID, nil
		}
		available = append(available, fmt.Sprintf("%s (%s)", r.Name, r.ID))
		if r.Name == value {
			matches = append(matches, r.ID)
		}
	}
	if _, known := state.ResidentNames[value]; known {
		return "", fmt.Errorf("resident id %q was removed; use an active resident id", value)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("resident name %q matches: %s; use an id", value, strings.Join(matches, ", "))
	}
	return "", fmt.Errorf("no resident %q; active residents: %s", value, strings.Join(available, ", "))
}
