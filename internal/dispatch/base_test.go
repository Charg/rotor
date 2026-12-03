package dispatch_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/testutil"
)

// withOrigin gives e's repository a bare "origin" that is one commit ahead of the main checkout,
// as when PRs merge on GitHub, and returns origin's tip.
func withOrigin(t *testing.T, e *env) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, e.root, "clone", "-q", "--bare", e.root, origin)
	testutil.Git(t, e.root, "remote", "add", "origin", origin)
	// Someone else's merge lands on origin's main.
	other := filepath.Join(t.TempDir(), "other")
	testutil.Git(t, e.root, "clone", "-q", origin, other)
	testutil.Git(t, other, "commit", "-q", "--allow-empty", "-m", "merged elsewhere")
	testutil.Git(t, other, "push", "-q", "origin", "main")
	testutil.Git(t, e.root, "fetch", "-q", "origin")
	testutil.Git(t, e.root, "remote", "set-head", "origin", "main")
	tip := testutil.Git(t, other, "rev-parse", "HEAD")
	// The main checkout hasn't caught up: its HEAD and origin/main are behind origin.
	testutil.Git(t, e.root, "update-ref", "refs/remotes/origin/main", "HEAD")
	return tip
}

func TestDispatchBranchesFromRemote(t *testing.T) {
	e := newEnv(t)
	tip := withOrigin(t, e)
	head := testutil.Git(t, e.root, "rev-parse", "HEAD")
	if _, err := e.d.DispatchFeature(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	plan := e.plan(t)
	if got := testutil.Git(t, plan.Worktree, "rev-parse", "HEAD"); got != tip || got == head {
		t.Errorf("branch starts at %s, want origin's tip %s (local HEAD %s)", got, tip, head)
	}
	if got := testutil.Git(t, e.root, "rev-parse", "HEAD"); got != head {
		t.Errorf("main checkout moved to %s", got)
	}
}

func TestDispatchFetchFailsFallsBackToHead(t *testing.T) {
	e := newEnv(t)
	testutil.Git(t, e.root, "remote", "add", "origin", filepath.Join(t.TempDir(), "gone.git"))
	head := testutil.Git(t, e.root, "rev-parse", "HEAD")
	if _, err := e.d.DispatchFeature(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, e.plan(t).Worktree, "rev-parse", "HEAD"); got != head {
		t.Errorf("branch starts at %s, want HEAD %s", got, head)
	}
	evs, _ := events.Read(e.root)
	var warned bool
	for _, ev := range evs {
		if ev.Ticket == "00001" && strings.HasPrefix(ev.Detail, "warning: fetch origin main failed") &&
			strings.Contains(ev.Detail, "cut rotor/00001-rotor from HEAD") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("no warning event: %+v", evs)
	}
}

func TestDispatchNoRemoteUsesHead(t *testing.T) {
	e := newEnv(t)
	head := testutil.Git(t, e.root, "rev-parse", "HEAD")
	if _, err := e.d.DispatchFeature(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, e.plan(t).Worktree, "rev-parse", "HEAD"); got != head {
		t.Errorf("branch starts at %s, want HEAD %s", got, head)
	}
	evs, _ := events.Read(e.root)
	for _, ev := range evs {
		if strings.Contains(ev.Detail, "warning") {
			t.Errorf("warning with no remote: %+v", ev)
		}
	}
}

// An existing branch is checked out as it is: never moved to origin's tip.
func TestDispatchReusesBranchUnchanged(t *testing.T) {
	e := newEnv(t)
	withOrigin(t, e)
	plan := e.plan(t)
	testutil.Git(t, e.root, "branch", plan.Branch)
	at := testutil.Git(t, e.root, "rev-parse", plan.Branch)
	if _, err := e.d.DispatchFeature(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, plan.Worktree, "rev-parse", "HEAD"); got != at {
		t.Errorf("branch moved to %s, want %s", got, at)
	}
}
