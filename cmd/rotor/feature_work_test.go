package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/testutil"
)

// workProject is a repo with feature 00001 in progress on branch feat (tickets 01 and 02 ready) and
// feature 00002 with ticket 01 ready, and a linked worktree on feat to run from.
func workProject(t *testing.T) (repo, wt string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	testutil.WriteFile(t, repo, ".scratch/one-00001/spec.md", "---\nstatus: in-progress\nbranch: \"feat\"\n---\n# One\n")
	testutil.WriteFile(t, repo, ".scratch/one-00001/issues/01-a.md", "---\ntitle: A\nstatus: ready\n---\n")
	testutil.WriteFile(t, repo, ".scratch/one-00001/issues/02-b.md", "---\ntitle: B\nstatus: ready\n---\n")
	testutil.WriteFile(t, repo, ".scratch/two-00002/spec.md", "---\nstatus: in-progress\nbranch: \"two\"\n---\n# Two\n")
	testutil.WriteFile(t, repo, ".scratch/two-00002/issues/01-c.md", "---\ntitle: C\nstatus: ready\n---\n")
	wt = t.TempDir() + "/wt"
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feat", wt)
	testutil.Git(t, repo, "branch", "two")
	testutil.Git(t, wt, "commit", "-q", "--allow-empty", "-m", "feat: a\n\nRotor-Ticket: 00001/01")
	return repo, wt
}

func TestTicketDoneCommand(t *testing.T) {
	repo, wt := workProject(t)
	t.Setenv(envFeature, "00001")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no trailer", []string{"done", "02"}, `no commit on feat has the trailer "Rotor-Ticket: 00001/02"`},
		{"another feature's ticket", []string{"done", "00002/01"}, "worker for feature 00001 may not act on ticket 00002/01"},
		{"bad number", []string{"done", "x"}, "invalid ticket number"},
		{"another feature's ticket by another command", []string{"ready", "00002/01"}, "worker for feature 00001 may not act on ticket 00002/01"},
		{"fail own ticket", []string{"fail", "00001/02"}, "ready → failed is for human or rotor, not worker"},
		{"submit a ticket", []string{"submit"}, "worker-only command: $ROTOR_TICKET is not set"},
	} {
		if _, _, err := run(t, append([]string{"-C", wt, "ticket"}, tc.args...)...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	if evs, _ := events.Read(repo); len(evs) != 0 {
		t.Fatalf("refused commands logged %v", evs)
	}

	out, _, err := run(t, "-C", wt, "ticket", "done", "01")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "00001/01: ready → done" {
		t.Errorf("out = %q", out)
	}
	if !strings.Contains(readFile(t, repo, ".scratch/one-00001/issues/01-a.md"), "status: done") {
		t.Error("ticket 01 not done")
	}
	if _, _, err := run(t, "-C", wt, "ticket", "done", "00001/01"); err == nil || !strings.Contains(err.Error(), "is done, not ready") {
		t.Errorf("done twice: err = %v", err)
	}

	t.Setenv(envFeature, "")
	if _, _, err := run(t, "-C", wt, "ticket", "done", "02"); err == nil || !strings.Contains(err.Error(), "$ROTOR_FEATURE is not set") {
		t.Errorf("done by a human: err = %v", err)
	}
}

func TestFeatureSubmitCommand(t *testing.T) {
	repo, wt := workProject(t)
	if _, _, err := run(t, "-C", wt, "feature", "submit"); err == nil || !strings.Contains(err.Error(), "$ROTOR_FEATURE is not set") {
		t.Errorf("submit by a human: err = %v", err)
	}
	t.Setenv(envFeature, "00001")
	if _, _, err := run(t, "-C", wt, "feature", "submit", "00002"); err == nil || !strings.Contains(err.Error(), "may not act on feature 00002") {
		t.Errorf("submit another feature: err = %v", err)
	}
	if _, _, err := run(t, "-C", wt, "feature", "submit"); err == nil || !strings.Contains(err.Error(), "write the result to") {
		t.Errorf("submit without a result: err = %v", err)
	}
	testutil.WriteFile(t, repo, ".rotor/results/00001.md", "result\n")
	if _, _, err := run(t, "-C", wt, "feature", "submit"); err == nil || !strings.Contains(err.Error(), "01 is ready, 02 is ready") {
		t.Errorf("submit with open tickets: err = %v", err)
	}
	for _, f := range []string{"01-a", "02-b"} {
		testutil.WriteFile(t, repo, ".scratch/one-00001/issues/"+f+".md", "---\nstatus: done\n---\n")
	}
	out, _, err := run(t, "-C", wt, "feature", "submit", "00001")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "00001: in-progress → grading" {
		t.Errorf("out = %q", out)
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
