package main

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
)

// mergeProject is a repo with no remote (merge_policy pr falls back to local), ticket 01 in review,
// and its branch diverged from main.
func mergeProject(t *testing.T) string {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "rotor-test", "GIT_AUTHOR_EMAIL": "rotor@example.invalid",
		"GIT_COMMITTER_NAME": "rotor-test", "GIT_COMMITTER_EMAIL": "rotor@example.invalid",
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null", envTicket: "",
	} {
		t.Setenv(k, v)
	}
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, repo, ".scratch/rotor-00001/issues/01-model.md",
		"---\ntitle: Ticket model\nstatus: review\n---\nbody\n")
	testutil.Git(t, repo, "checkout", "-q", "-b", "rotor/00001-01-model")
	testutil.Git(t, repo, "commit", "-q", "--allow-empty", "-m", "work")
	testutil.Git(t, repo, "checkout", "-q", "main")
	testutil.Git(t, repo, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	return repo
}

func TestTicketMerge(t *testing.T) {
	repo := mergeProject(t)

	_, stderr, err := run(t, "-C", repo, "ticket", "merge", "00001/01")
	if err == nil || !strings.Contains(err.Error(), "diverged from main") || !strings.Contains(err.Error(), "--merge-commit") {
		t.Fatalf("merge without --merge-commit = %v", err)
	}
	if !strings.Contains(stderr, "warning: merge_policy pr, but the repository has no remote: falling back to local") {
		t.Fatalf("stderr %q", stderr)
	}

	out, _, err := run(t, "-C", repo, "ticket", "merge", "00001/01", "--merge-commit")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00001/01 → done: merge commit") {
		t.Fatalf("stdout %q", out)
	}
	if got := testutil.Git(t, repo, "rev-list", "--count", "--merges", "HEAD"); got != "1" {
		t.Fatalf("merge commits on main: %s", got)
	}
}

func TestTicketMergeRefusesWorker(t *testing.T) {
	repo := mergeProject(t)
	t.Setenv(envTicket, "00001/01")
	if _, _, err := run(t, "-C", repo, "ticket", "merge", "00001/01"); err == nil || !strings.Contains(err.Error(), "workers may not merge") {
		t.Fatalf("merge as a worker = %v", err)
	}
}

func TestFeatureMerge(t *testing.T) {
	repo := mergeProject(t)
	testutil.WriteFile(t, repo, ".scratch/rotor-00001/issues/01-model.md", "---\ntitle: Ticket model\nstatus: done\n---\nbody\n")
	testutil.WriteFile(t, repo, ".scratch/rotor-00001/spec.md",
		"---\nstatus: review\nbranch: rotor/00001-01-model\n---\n# The feature\n")
	out, _, err := run(t, "-C", repo, "feature", "merge", "00001", "--merge-commit")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00001 → done: merge commit") {
		t.Fatalf("stdout %q", out)
	}
	if msg := testutil.Git(t, repo, "log", "-1", "--format=%B"); !strings.Contains(msg, "rotor feature 00001") {
		t.Errorf("merge commit message %q", msg)
	}
}
