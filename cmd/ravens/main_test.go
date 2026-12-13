package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/progamesigner/ravens-rest/internal/server"
)

func TestCLIHelper(t *testing.T) {
	switch os.Getenv("RAVENS_TEST_CLI") {
	case "serve":
		if err := run([]string{"serve", "-public", "127.0.0.1:0", "-owner", "127.0.0.1:0"}); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	case "owner-token", "state":
		if err := run([]string{os.Getenv("RAVENS_TEST_CLI")}); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
}

func TestOwnerTokenEnvironment(t *testing.T) {
	for _, override := range []string{"", "ro_test_override"} {
		t.Run("override="+override, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("RAVENS_DATA", dir)
			t.Setenv("RAVENS_OWNER_TOKEN", override)
			fileToken, err := server.OwnerToken(dir)
			if err != nil {
				t.Fatal(err)
			}
			want := fileToken
			if override != "" {
				want = override
			}
			helper := func(command string) *exec.Cmd {
				cmd := exec.Command(os.Args[0], "-test.run=^TestCLIHelper$")
				cmd.Env = append(os.Environ(), "RAVENS_TEST_CLI="+command)
				return cmd
			}
			out, err := helper("owner-token").CombinedOutput()
			if err != nil {
				t.Fatalf("owner-token: %v: %s", err, out)
			}
			if strings.TrimSpace(string(out)) != want {
				t.Errorf("owner-token did not print effective token")
			}
			cmd := helper("serve")
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() })
			ready := make(chan string, 1)
			go func() {
				scanner := bufio.NewScanner(stderr)
				for scanner.Scan() {
					for _, field := range strings.Fields(scanner.Text()) {
						if strings.HasPrefix(field, "owner=") {
							ready <- strings.TrimSuffix(strings.TrimPrefix(field, "owner="), "/api")
							return
						}
					}
				}
				ready <- ""
			}()
			select {
			case ownerURL := <-ready:
				if ownerURL == "" {
					t.Fatal("serve exited before ready")
				}
				t.Setenv("RAVENS_OWNER_URL", ownerURL)
			case <-time.After(10 * time.Second):
				t.Fatal("serve did not start")
			}
			out, err = helper("state").CombinedOutput()
			if err != nil {
				t.Errorf("CLI state: %v: %s", err, out)
			}
			stored, err := os.ReadFile(dir + "/owner-token")
			if err != nil || strings.TrimSpace(string(stored)) != fileToken {
				t.Fatal("override changed stored token", err)
			}
		})
	}
}

func TestCLIResidentSelection(t *testing.T) {
	residents := []map[string]string{
		{"id": "id-a", "name": "Same"},
		{"id": "id-b", "name": "Same"},
		{"id": "id-c", "name": "Unique"},
		{"id": "id-d", "name": "retired"},
	}
	var method, path string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/state" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"residents":     residents,
				"residentNames": map[string]string{"retired": "Former", "id-d": "retired"},
			})
			return
		}
		method, path = r.Method, r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	t.Setenv("RAVENS_OWNER_URL", srv.URL)
	t.Setenv("RAVENS_OWNER_TOKEN", "test")
	for _, tc := range []struct{ value, want, message string }{
		{"retired", "", "removed"}, {"id-d", "id-d", ""},
		{"id-a", "id-a", ""}, {"Unique", "id-c", ""}, {"Same", "", "id-a, id-b"}, {"missing", "", "Unique (id-c)"},
	} {
		id, err := resolveResident(tc.value)
		if id != tc.want || (tc.message == "" && err != nil) || (tc.message != "" && (err == nil || !strings.Contains(err.Error(), tc.message))) {
			t.Fatalf("resolve %q: %q %v", tc.value, id, err)
		}
	}
	for _, tc := range []struct {
		args                []string
		method, path, field string
	}{
		{[]string{"dispatch", "Unique", "Task"}, "POST", "/api/tasks", "to"},
		{[]string{"resident", "wake", "Unique", "{\"type\":\"none\"}"}, "PATCH", "/api/residents/id-c", ""},
		{[]string{"resident", "token", "Unique"}, "POST", "/api/residents/id-c/token", ""},
		{[]string{"resident", "rm", "Unique"}, "DELETE", "/api/residents/id-c", ""},
		{[]string{"connect", "approve", "request", "-resident", "Unique"}, "POST", "/api/connections/requests/request/approve", "resident"},
		{[]string{"resident", "add", "Same"}, "POST", "/api/residents", "name"},
	} {
		body = nil
		if err := run(tc.args); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if method != tc.method || path != tc.path {
			t.Fatalf("%v: %s %s", tc.args, method, path)
		}
		if tc.field != "" {
			want := "id-c"
			if tc.field == "name" {
				want = "Same"
				if _, ok := body["id"]; ok {
					t.Fatal("CLI supplied a resident id")
				}
			}
			if body[tc.field] != want {
				t.Fatalf("%v: %+v", tc.args, body)
			}
		}
	}
	if err := run([]string{"resident", "add", "Same", "-id", "chosen"}); err == nil {
		t.Fatal("CLI accepted caller id")
	}
}

func TestCLIShowsResidentNamesInReferences(t *testing.T) {
	state := map[string]any{"tasks": []any{map[string]any{"to": "old-id", "from": "new-id"}}}
	addResidentNames(state, map[string]string{"old-id": "Old name", "new-id": "New name"})
	task := state["tasks"].([]any)[0].(map[string]any)
	if task["toName"] != "Old name" || task["fromName"] != "New name" || task["to"] != "old-id" {
		t.Fatal(task)
	}
}
