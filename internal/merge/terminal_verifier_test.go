package merge_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// TerminalVerifier runs rotor grade verify --landing headless in the landing worktree, detached at
// the target, labelled as the job's verifier; Stop removes the terminal and the worktree.
func TestTerminalVerifier(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	core := hctest.New()
	v := merge.TerminalVerifier{D: &dispatch.Dispatcher{Config: cfg, Core: core, Git: gitx.Git{}}, Rotor: "/bin/rotor"}
	f, err := job.Find(cfg.Data, 1)
	if err != nil {
		t.Fatal(err)
	}
	target := testutil.Git(t, cfg.Root, "rev-parse", branch)
	verdict := merge.LandingVerdictPath(cfg.Data, id1, target)
	ctx := t.Context()

	run, err := v.Start(ctx, f, target, verdict)
	if err != nil {
		t.Fatal(err)
	}
	if want := dispatch.LandingWorktree(cfg, 1); run.Worktree != want {
		t.Fatalf("worktree %s, want %s", run.Worktree, want)
	}
	if head := testutil.Git(t, run.Worktree, "rev-parse", "HEAD"); head != target {
		t.Fatalf("landing worktree at %s, want %s", head, target)
	}
	term, err := core.Get(ctx, run.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if term.Label(hc.LabelRole) != hc.RoleVerifier || term.Job() != "00001" || !term.Judges() {
		t.Fatalf("labels %v", term.Labels)
	}
	runs := core.CallsTo("terminal.run")
	p := runs[len(runs)-1].(hc.RunParams)
	if want := append([]string{"/bin/rotor"}, grade.LandingVerifyArgs(1)...); !slices.Equal(p.Argv, want) || p.Cwd != run.Worktree ||
		p.Env[grade.EnvVerdict] != verdict {
		t.Fatalf("run %+v", p)
	}
	if alive, err := v.Alive(ctx, run); err != nil || !alive {
		t.Fatalf("Alive = %v, %v", alive, err)
	}
	if err := core.Finish(run.Terminal, 0); err != nil {
		t.Fatal(err)
	}
	if alive, err := v.Alive(ctx, run); err != nil || alive {
		t.Fatalf("Alive after it finished = %v, %v", alive, err)
	}
	if err := v.Stop(ctx, f, run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("landing worktree left: %v", err)
	}
	if alive, err := v.Alive(ctx, run); err != nil || alive {
		t.Fatalf("Alive after Stop = %v, %v", alive, err)
	}
}
