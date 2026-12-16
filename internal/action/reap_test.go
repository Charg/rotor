package action

import (
	"errors"
	"os"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
)

// A failed job's branch with commits is backed up, and rotor reap's line names the backup.
func TestReapBackupNoted(t *testing.T) {
	root := testutil.GitRepo(t)
	testutil.WriteFile(t, root, "jobs/f-00004/spec.md", "---\nstatus: failed\n---\n\n# F\n")
	cfg := config.Default(root)
	cfg.Data = root
	f, err := job.Find(root, 4)
	if err != nil {
		t.Fatal(err)
	}
	plan := dispatch.JobPlanFor(cfg, f)
	testutil.Git(t, root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)
	testutil.WriteFile(t, plan.Worktree, "w.txt", "w\n")
	testutil.Git(t, plan.Worktree, "add", "w.txt")
	testutil.Git(t, plan.Worktree, "commit", "-q", "-m", "w")

	d := &dispatch.Dispatcher{Config: cfg, Core: hctest.New(), Git: gitx.Git{}}
	_, line, err := Reap(t.Context(), d, 4, dispatch.ReapOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "00004: removed worktree " + plan.Worktree + "; branch " + plan.Branch + " backed up to rotor/backup/00004"; line != want {
		t.Errorf("line %q, want %q", line, want)
	}
}

// A failing teardown goes into rotor reap's line; the worktree and branch still go.
func TestReapTeardownFailsNoted(t *testing.T) {
	root, data := testutil.GitRepo(t), t.TempDir() // apart, so a state path built from Root fails
	testutil.WriteFile(t, data, "jobs/f-00004/spec.md", "---\nstatus: done\n---\n\n# F\n")
	cfg := config.Default(root)
	cfg.Data = data
	cfg.Teardown = []string{"false"}
	f, err := job.Find(data, 4)
	if err != nil {
		t.Fatal(err)
	}
	plan := dispatch.JobPlanFor(cfg, f)
	testutil.Git(t, root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)

	d := &dispatch.Dispatcher{Config: cfg, Core: hctest.New(), Git: gitx.Git{}}
	res, line, err := Reap(t.Context(), d, 4, dispatch.ReapOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := "00004: removed worktree " + plan.Worktree + "; branch " + plan.Branch + `; teardown failed: "false": exit status 1`
	if line != want || res.Teardown == "" {
		t.Errorf("line %q, want %q (result %+v)", line, want, res)
	}
	if _, err := os.Stat(plan.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree kept after a failed teardown (%v)", err)
	}
}
