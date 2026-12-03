package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/testutil"
)

// A board (here: the lock taken from a second file descriptor) owns dispatch: dispatch, grade and
// reap refuse and change nothing.
func TestCommandsRefuseWhileBoardHoldsLock(t *testing.T) {
	repo, wt := project(t)
	testutil.WriteFile(t, repo, ".scratch/rotor-00001/issues/03-grading.md",
		"---\ntitle: Grading\nstatus: grading\nworktree: "+wt+"\n---\n## Acceptance criteria\n- [ ] it works\n")
	core := fakeCore(t)
	release, held, err := lock.Try(repo)
	if err != nil || !held {
		t.Fatalf("take lock: held=%v err=%v", held, err)
	}
	defer release()

	issues := filepath.Join(repo, ".scratch/rotor-00001/issues")
	before := snapshot(t, issues)
	worktrees := testutil.Git(t, repo, "worktree", "list")

	for _, args := range [][]string{
		{"dispatch", "00001/02"},
		{"grade", "00001/03"},
		{"grade", "--wait", "00001/03"},
		{"reap", "--force", "00001/02"},
	} {
		_, _, err := run(t, append([]string{"-C", wt}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "a rotor board is running and owns dispatch; use the board, or stop it") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	if calls := core.Calls(); len(calls) != 0 {
		t.Errorf("core calls = %+v", calls)
	}
	if got := snapshot(t, issues); got != before {
		t.Errorf("tickets changed:\n%s\nwant\n%s", got, before)
	}
	if got := testutil.Git(t, repo, "worktree", "list"); got != worktrees {
		t.Errorf("worktrees = %s, want %s", got, worktrees)
	}
	if evs, err := events.Read(repo); err != nil || len(evs) != 0 {
		t.Errorf("events = %+v, %v", evs, err)
	}
}

// With the lock free, a command holds it while it runs (a board started then opens read-only) and
// frees it on exit.
func TestCommandsHoldLockWhileRunning(t *testing.T) {
	repo, wt := project(t)
	fakeCore(t)
	inner := newCore
	var heldDuring []bool
	newCore = func(ctx context.Context) (hc.API, error) {
		release, held, err := lock.Try(repo)
		if err != nil {
			t.Fatal(err)
		}
		release()
		heldDuring = append(heldDuring, held)
		return inner(ctx)
	}

	if _, _, err := run(t, "-C", wt, "dispatch", "00001/02"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "-C", wt, "reap", "--force", "00001/02"); err != nil {
		t.Fatal(err)
	}
	if len(heldDuring) != 2 || heldDuring[0] || heldDuring[1] {
		t.Errorf("a board could take the lock while a command ran: %v", heldDuring)
	}
	release, held, err := lock.Try(repo)
	if err != nil || !held {
		t.Fatalf("lock after commands: held=%v err=%v", held, err)
	}
	release()
}

// snapshot is the concatenated contents of the files in dir, in name order.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(e.Name() + "\n" + string(data))
	}
	return b.String()
}
