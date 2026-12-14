package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func run(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := newRootCmd(&out, &errb)
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(t.Context())
	return out.String(), errb.String(), err
}

// project creates a repo with two tickets and a linked worktree, returning both paths.
func project(t *testing.T) (repo, wt string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/01-model.md",
		"---\ntitle: Ticket model\nstatus: done\n---\nbody one\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/02-states.md",
		"---\ntitle: State machine\nstatus: ready\nblocked_by: [\"01\"]\ntouches: [\"internal/ticket/**\"]\n---\nbody two\n")
	wt = filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	return repo, wt
}

func TestTicketLsFromLinkedWorktree(t *testing.T) {
	_, wt := project(t)
	out, _, err := run(t, "-C", wt, "ticket", "ls")
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for line := range strings.Lines(out) {
		rows = append(rows, strings.Join(strings.Fields(line), " "))
	}
	want := []string{
		"ID STATUS TITLE BLOCKED BY",
		"00001/01 done Ticket model",
		"00001/02 ready State machine 00001/01",
	}
	if strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows = %q, want %q", rows, want)
	}
}

func TestTicketLsJSON(t *testing.T) {
	repo, _ := project(t)
	out, _, err := run(t, "-C", repo, "ticket", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(got) != 2 {
		t.Fatalf("got %d tickets", len(got))
	}
	first, second := got[0], got[1]
	if first["id"] != "00001/01" || first["status"] != "done" || first["feature"] != "rotor" {
		t.Errorf("first = %v", first)
	}
	if b, ok := first["blocked_by"].([]any); !ok || len(b) != 0 {
		t.Errorf("empty blocked_by must be [], got %v", first["blocked_by"])
	}
	if b, _ := second["blocked_by"].([]any); len(b) != 1 || b[0] != "00001/01" {
		t.Errorf("second blocked_by = %v", second["blocked_by"])
	}
	for _, key := range []string{"slug", "title", "touches", "path"} {
		if _, ok := first[key]; !ok {
			t.Errorf("missing key %q", key)
		}
	}
	// A ticket's run is its job's: rotor job ls --json has it.
	for _, key := range []string{"attempts", "worker", "branch", "worktree", "pr"} {
		if _, ok := first[key]; ok {
			t.Errorf("ticket JSON has %q", key)
		}
	}
}

func TestTicketLsWarnsOnBrokenTicket(t *testing.T) {
	repo, _ := project(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/03-broken.md", "no frontmatter\n")
	out, stderr, err := run(t, "-C", repo, "ticket", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "warning:") || !strings.Contains(stderr, "03-broken.md") {
		t.Errorf("stderr = %q", stderr)
	}
	if !strings.Contains(out, "00001/02") {
		t.Errorf("good tickets still listed, got:\n%s", out)
	}
}

func TestTicketShow(t *testing.T) {
	repo, _ := project(t)
	out, _, err := run(t, "-C", repo, "ticket", "show", "1/2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "02-states.md\n---\ntitle: State machine") || !strings.HasSuffix(out, "body two\n") {
		t.Errorf("show output:\n%s", out)
	}
	if _, _, err := run(t, "-C", repo, "ticket", "show", "1/9"); err == nil || !strings.Contains(err.Error(), "no ticket 00001/09") {
		t.Errorf("missing ticket err = %v", err)
	}
}

func TestInvalidConfigIsReported(t *testing.T) {
	repo, _ := project(t)
	testutil.WriteFile(t, repo, "rotor.toml", "max_workers = = 1\n")
	_, _, err := run(t, "-C", repo, "ticket", "ls")
	if err == nil || !strings.Contains(err.Error(), "rotor.toml:1:") {
		t.Fatalf("err = %v", err)
	}
}

func TestOutsideRepo(t *testing.T) {
	_, _, err := run(t, "-C", t.TempDir(), "ticket", "ls")
	if err == nil || !strings.Contains(err.Error(), "not inside a git repository") {
		t.Fatalf("err = %v", err)
	}
}

// rotor doctor refuses to run, naming them, while tickets are still in the per-ticket lifecycle.
func TestDoctorRefusesLegacyTickets(t *testing.T) {
	repo, _ := project(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/03-working.md",
		"---\ntitle: Working\nstatus: in-progress\nworker: t3\nattempts: 1\n---\nbody\n")
	out, _, err := run(t, "-C", repo, "doctor")
	if _, ok := errors.AsType[*ticket.LegacyError](err); !ok {
		t.Fatalf("doctor = %v, want a *ticket.LegacyError", err)
	}
	if !strings.Contains(err.Error(), "1 ticket still in the per-ticket lifecycle") || !strings.Contains(err.Error(), "00001/03 (in-progress)") {
		t.Errorf("err = %v", err)
	}
	if out != "" {
		t.Errorf("doctor ran its checks anyway:\n%s", out)
	}
}
