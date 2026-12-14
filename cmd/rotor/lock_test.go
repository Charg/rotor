package main

import (
	"context"
	"io/fs"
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
	repo, wt := gradingProject(t)
	core := fakeCore(t)
	release, held, err := lock.Try(dataDir(t, repo))
	if err != nil || !held {
		t.Fatalf("take lock: held=%v err=%v", held, err)
	}
	defer release()

	dir := filepath.Join(dataDir(t, repo), "jobs/rotor-00001")
	before := snapshot(t, dir)
	worktrees := testutil.Git(t, repo, "worktree", "list")

	for _, args := range [][]string{
		{"dispatch", "00001"},
		{"grade", "00001"},
		{"grade", "--wait", "00001"},
		{"reap", "--force", "00001"},
	} {
		_, _, err := run(t, append([]string{"-C", wt}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "a rotor board is running and owns dispatch; use the board, or stop it") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	if calls := core.Calls(); len(calls) != 0 {
		t.Errorf("core calls = %+v", calls)
	}
	if got := snapshot(t, dir); got != before {
		t.Errorf("feature changed:\n%s\nwant\n%s", got, before)
	}
	if got := testutil.Git(t, repo, "worktree", "list"); got != worktrees {
		t.Errorf("worktrees = %s, want %s", got, worktrees)
	}
	if evs, err := events.Read(dataDir(t, repo)); err != nil || len(evs) != 0 {
		t.Errorf("events = %+v, %v", evs, err)
	}
}

// With the lock free, a command holds it while it runs (a board started then opens read-only) and
// frees it on exit.
func TestCommandsHoldLockWhileRunning(t *testing.T) {
	repo, wt := readyProject(t)
	fakeCore(t)
	inner := newCore
	var heldDuring []bool
	newCore = func(ctx context.Context) (hc.API, error) {
		release, held, err := lock.Try(dataDir(t, repo))
		if err != nil {
			t.Fatal(err)
		}
		release()
		heldDuring = append(heldDuring, held)
		return inner(ctx)
	}

	if _, _, err := run(t, "-C", wt, "dispatch", "00001"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "-C", wt, "reap", "--force", "00001"); err != nil {
		t.Fatal(err)
	}
	if len(heldDuring) != 2 || heldDuring[0] || heldDuring[1] {
		t.Errorf("a board could take the lock while a command ran: %v", heldDuring)
	}
	release, held, err := lock.Try(dataDir(t, repo))
	if err != nil || !held {
		t.Fatalf("lock after commands: held=%v err=%v", held, err)
	}
	release()
}

// snapshot is the concatenated contents of the files under dir, in path order.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		b.WriteString(path + "\n" + string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
