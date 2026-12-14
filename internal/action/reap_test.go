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
	res, line, err := Reap(t.Context(), d, 4, false)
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
