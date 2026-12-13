package main

import (
	"bufio"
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
