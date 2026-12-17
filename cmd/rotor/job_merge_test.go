package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
)

// mergeProject is a repo with no remote (merge_policy pr falls back to local), job 00001 in
// review with its one ticket done, and the job's branch diverged from main.
func mergeProject(t *testing.T) string {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "rotor-test", "GIT_AUTHOR_EMAIL": "rotor@example.invalid",
		"GIT_COMMITTER_NAME": "rotor-test", "GIT_COMMITTER_EMAIL": "rotor@example.invalid",
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null", envJob: "",
	} {
		t.Setenv(k, v)
	}
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/01-model.md", "---\ntitle: Ticket model\nstatus: done\n---\nbody\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/spec.md",
		"---\nstatus: merging\nbranch: rotor/00001-rotor\n---\n# The feature\n")
	testutil.Git(t, repo, "checkout", "-q", "-b", "rotor/00001-rotor")
	testutil.Git(t, repo, "commit", "-q", "--allow-empty", "-m", "work")
	testutil.Git(t, repo, "checkout", "-q", "main")
	testutil.Git(t, repo, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	return repo
}

func TestJobMerge(t *testing.T) {
	repo := mergeProject(t)

	_, stderr, err := run(t, "-C", repo, "job", "merge", "00001")
	if err == nil || !strings.Contains(err.Error(), "diverged from main") || !strings.Contains(err.Error(), "--merge-commit") {
		t.Fatalf("merge without --merge-commit = %v", err)
	}
	if !strings.Contains(stderr, "warning: merge_policy pr, but the repository has no remote: falling back to local") {
		t.Fatalf("stderr %q", stderr)
	}

	out, _, err := run(t, "-C", repo, "job", "merge", "00001", "--merge-commit")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00001 → done: merge commit") {
		t.Fatalf("stdout %q", out)
	}
	if got := testutil.Git(t, repo, "rev-list", "--count", "--merges", "HEAD"); got != "1" {
		t.Fatalf("merge commits on main: %s", got)
	}
	if msg := testutil.Git(t, repo, "log", "-1", "--format=%B"); !strings.Contains(msg, "rotor job 00001") {
		t.Errorf("merge commit message %q", msg)
	}
}

func TestJobMergeRefusesWorker(t *testing.T) {
	repo := mergeProject(t)
	t.Setenv(envJob, "00001")
	if _, _, err := run(t, "-C", repo, "job", "merge", "00001"); err == nil || !strings.Contains(err.Error(), "workers may not merge") {
		t.Fatalf("merge as a worker = %v", err)
	}
}

func TestJobMergeSquashPush(t *testing.T) {
	repo := mergeProject(t)
	testutil.WriteFile(t, repo, "rotor.toml", "merge_policy = \"local\"\nlocal_squash = true\nlocal_push = true\n")
	bare := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, repo, "init", "-q", "--bare", bare)
	testutil.Git(t, repo, "remote", "add", "origin", bare)
	testutil.Git(t, repo, "push", "-q", "origin", "main")
	testutil.Git(t, repo, "remote", "set-head", "origin", "main")

	if _, _, err := run(t, "-C", repo, "job", "merge", "00001", "--merge-commit"); err == nil ||
		!strings.Contains(err.Error(), "a squash is always one commit: drop --merge-commit") {
		t.Fatalf("merge --merge-commit under local_squash = %v", err)
	}
	out, _, err := run(t, "-C", repo, "job", "merge", "00001")
	if err != nil {
		t.Fatal(err)
	}
	head := testutil.Git(t, repo, "rev-parse", "HEAD")
	if want := "00001 → done: squashed " + head[:7] + " onto main, pushed to origin\n"; out != want {
		t.Fatalf("stdout %q, want %q", out, want)
	}
	if got := testutil.Git(t, bare, "rev-parse", "main"); got != head {
		t.Fatalf("origin's main %s, want %s", got, head)
	}
	if msg := testutil.Git(t, repo, "log", "-1", "--format=%B"); !strings.HasSuffix(msg, "Rotor-Job: 00001") {
		t.Errorf("squash message %q", msg)
	}
}
