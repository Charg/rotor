package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/inbox"
)

// rotor inbox --hook prints nothing and exits 0 without an inbox, with an unreadable one or on bad
// input; with mail it prints the hook's JSON and marks it read.
func TestInboxHook(t *testing.T) {
	t.Setenv(inbox.Env, "")
	stdin := `{"hook_event_name":"PostToolUse"}`
	if out, errOut, err := runStdin(t, stdin, "inbox", "--hook"); err != nil || out != "" || errOut != "" {
		t.Errorf("no inbox: %q, %q, %v", out, errOut, err)
	}

	dir := filepath.Join(t.TempDir(), "inbox")
	t.Setenv(inbox.Env, dir)
	if out, _, err := runStdin(t, stdin, "inbox", "--hook"); err != nil || out != "" {
		t.Errorf("empty inbox: %q, %v", out, err)
	}
	if out, errOut, err := runStdin(t, "garbage", "inbox", "--hook"); err != nil || out != "" || errOut == "" {
		t.Errorf("bad input: %q, %q, %v", out, errOut, err)
	}

	// An unreadable inbox: pending/ is a file.
	bad := filepath.Join(t.TempDir(), "bad")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, inbox.PendingDir), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(inbox.Env, bad)
	if out, errOut, err := runStdin(t, stdin, "inbox", "--hook"); err != nil || out != "" || errOut == "" {
		t.Errorf("unreadable inbox: %q, %q, %v", out, errOut, err)
	}

	t.Setenv(inbox.Env, dir)
	p, err := inbox.Write(dir, "change course")
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := runStdin(t, `{"hook_event_name":"Stop"}`, "inbox", "--hook")
	if err != nil || !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, filepath.Base(p)) {
		t.Errorf("stop with mail: %q, %v", out, err)
	}
	if left, _ := inbox.Pending(dir); len(left) != 0 {
		t.Errorf("still pending: %v", left)
	}
}

// rotor inbox prints the worker's waiting messages and marks them read; given a job, a person
// sees its messages and leaves them waiting.
func TestInboxPrint(t *testing.T) {
	repo, wt := readyProject(t)
	data := dataDir(t, repo)
	dir := inbox.Dir(data, 1)
	if _, err := inbox.Write(dir, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.Write(dir, "second"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(inbox.Env, "")
	out, _, err := run(t, "-C", wt, "inbox", "00001")
	if err != nil || !strings.Contains(out, "first\n") || strings.Index(out, "first") > strings.Index(out, "second") {
		t.Fatalf("inbox 00001: %q, %v", out, err)
	}
	if left, _ := inbox.Pending(dir); len(left) != 2 {
		t.Errorf("a person's look took the messages: %v", left)
	}
	t.Setenv(inbox.Env, dir)
	if out, _, err := run(t, "-C", wt, "inbox"); err != nil || !strings.Contains(out, "second") {
		t.Fatalf("inbox: %q, %v", out, err)
	}
	if left, _ := inbox.Pending(dir); len(left) != 0 {
		t.Errorf("still pending: %v", left)
	}
	if out, _, _ := run(t, "-C", wt, "inbox"); strings.TrimSpace(out) != "no messages waiting" {
		t.Errorf("empty: %q", out)
	}
}
