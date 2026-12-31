package dispatch_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/testutil"
)

// A goal's measure worktree is a detached worktree owned by the goal: named
// <project>-goal-<slug>-measure, at the default branch's head, with setup run without a job and a
// slot whose record names the goal; removing it runs teardown and frees the slot.
func TestGoalDetachedWorktree(t *testing.T) {
	e, _ := reviewEnv(t)
	data := e.d.Config.Data
	out := t.TempDir()
	e.d.Config.Slots = config.Slots{Min: 4, Max: 4}
	e.d.Config.Setup = []string{`env | grep ^ROTOR_ | sort > "` + out + `/setup.env"`}
	e.d.Config.Teardown = []string{`echo "$ROTOR_SLOT" > "` + out + `/torn"`}
	rc := e.d.Config

	path := dispatch.MeasureWorktree(rc, "port")
	if want := filepath.Join(rc.WorktreeDir(), "proj-goal-port-measure"); path != want {
		t.Fatalf("MeasureWorktree = %s, want %s", path, want)
	}
	if slug, ok := dispatch.NamedGoal(rc, filepath.Base(path)); !ok || slug != "port" {
		t.Errorf("NamedGoal = %q, %v", slug, ok)
	}
	for _, base := range []string{"proj-goal--measure", "proj-goal-port", "other-goal-port-measure", "proj-00001-review", "00001"} {
		if slug, ok := dispatch.NamedGoal(rc, base); ok {
			t.Errorf("NamedGoal(%s) = %q", base, slug)
		}
	}
	if _, _, ok := dispatch.NamedSerial(rc, filepath.Base(path)); ok {
		t.Errorf("NamedSerial reads a serial from %s", path)
	}

	// The default branch's head is origin's main, not the job branch checked out last.
	head, err := e.d.DefaultHead(t.Context(), rc)
	if err != nil {
		t.Fatal(err)
	}
	if want := testutil.Git(t, e.root, "rev-parse", "origin/main"); head != want {
		t.Errorf("DefaultHead = %s, want origin/main %s", head, want)
	}

	if err := e.d.AddDetached(t.Context(), rc, path, head, dispatch.Owner{}); err == nil {
		t.Error("AddDetached with no owner succeeded")
	}
	if err := e.d.AddDetached(t.Context(), rc, path, head, dispatch.GoalOwner("port")); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, path, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
	if b := testutil.Git(t, path, "branch", "--show-current"); b != "" {
		t.Errorf("on branch %q, want detached", b)
	}
	env, err := os.ReadFile(filepath.Join(out, "setup.env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ROTOR_JOB=\n", "ROTOR_BRANCH=\n", "ROTOR_SLOT=4\n", "ROTOR_WORKTREE=" + path + "\n"} {
		if !strings.Contains(string(env), want) {
			t.Errorf("setup env lacks %q:\n%s", want, env)
		}
	}
	if recs := slotRecords(t, data); len(recs) != 1 || recs[0].Goal != "port" || recs[0].Job != "" || recs[0].Worktree != path {
		t.Errorf("slot records = %+v", recs)
	}

	note, err := e.d.RemoveDetached(t.Context(), rc, path, dispatch.GoalOwner("port"))
	if err != nil || note != "" {
		t.Fatalf("RemoveDetached = %q, %v", note, err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "torn")); string(b) != "4\n" {
		t.Errorf("teardown saw ROTOR_SLOT %q, want 4", b)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree left: %v", err)
	}
	if recs := slotRecords(t, data); len(recs) != 0 {
		t.Errorf("slot records after removal = %+v", recs)
	}
}

// With no remote the default head is the main checkout's HEAD.
func TestDefaultHeadNoRemote(t *testing.T) {
	e, _ := reviewEnv(t)
	testutil.Git(t, e.root, "remote", "remove", "origin")
	head, err := e.d.DefaultHead(t.Context(), e.d.Config)
	if err != nil {
		t.Fatal(err)
	}
	if want := testutil.Git(t, e.root, "rev-parse", "HEAD"); head != want {
		t.Errorf("DefaultHead = %s, want %s", head, want)
	}
}
