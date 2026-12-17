package dispatch_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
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
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	plan := e.plan(t)
	if got := testutil.Git(t, plan.Worktree, "rev-parse", "HEAD"); got != tip || got == head {
		t.Errorf("branch starts at %s, want origin's tip %s (local HEAD %s)", got, tip, head)
	}
	// The main checkout's main catches up with what base fetched, and the event log says so.
	if got := testutil.Git(t, e.root, "rev-parse", "main"); got != tip {
		t.Errorf("local main at %s, want fast-forwarded to %s", got, tip)
	}
	if !hasEvent(t, e.root, "00001", "main fast-forwarded "+head[:7]+" → "+tip[:7]+" (1 commit)") {
		t.Error("no fast-forward event")
	}
}

// A dirty main checkout is left alone and the event log says why; the branch is still cut from
// origin's tip.
func TestDispatchDirtyMainNotFastForwarded(t *testing.T) {
	e := newEnv(t)
	tip := withOrigin(t, e)
	testutil.WriteFile(t, e.root, "tracked.txt", "v1\n")
	testutil.Git(t, e.root, "add", "tracked.txt")
	testutil.WriteFile(t, e.root, "tracked.txt", "v2\n")
	head := testutil.Git(t, e.root, "rev-parse", "HEAD")
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, e.plan(t).Worktree, "rev-parse", "HEAD"); got != tip {
		t.Errorf("branch starts at %s, want origin's tip %s", got, tip)
	}
	if got := testutil.Git(t, e.root, "rev-parse", "main"); got != head {
		t.Errorf("dirty main moved to %s", got)
	}
	if !hasEvent(t, e.root, "00001", "main not fast-forwarded, 1 behind origin/main: uncommitted changes in the main checkout") {
		t.Error("no skipped fast-forward event")
	}
}

// hasEvent reports whether the event log has an event for ticket with exactly detail.
func hasEvent(t *testing.T, root, ticket, detail string) bool {
	t.Helper()
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Ticket == ticket && ev.Detail == detail {
			return true
		}
	}
	t.Logf("events: %+v", evs)
	return false
}

func TestDispatchFetchFailsFallsBackToHead(t *testing.T) {
	e := newEnv(t)
	testutil.Git(t, e.root, "remote", "add", "origin", filepath.Join(t.TempDir(), "gone.git"))
	head := testutil.Git(t, e.root, "rev-parse", "HEAD")
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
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
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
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
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, plan.Worktree, "rev-parse", "HEAD"); got != at {
		t.Errorf("branch moved to %s, want %s", got, at)
	}
}

// localAhead gives e's repository an origin it has pushed main to, then a local commit on main
// origin lacks, as a local merge leaves it; it returns that commit.
func localAhead(t *testing.T, e *env) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, e.root, "clone", "-q", "--bare", e.root, origin)
	testutil.Git(t, e.root, "remote", "add", "origin", origin)
	testutil.Git(t, e.root, "fetch", "-q", "origin")
	testutil.Git(t, e.root, "remote", "set-head", "origin", "main")
	testutil.Git(t, e.root, "commit", "-q", "--allow-empty", "-m", "merged locally")
	return testutil.Git(t, e.root, "rev-parse", "HEAD")
}

// Under merge_policy local without local_push a new branch is cut from local main, which has the
// local merges origin lacks; otherwise from origin's main as ever.
func TestDispatchLocalPolicyBranchesFromLocalMain(t *testing.T) {
	for _, tc := range []struct {
		name      string
		policy    string
		push      bool
		wantLocal bool
	}{
		{"local", config.MergeLocal, false, true},
		{"local with local_push", config.MergeLocal, true, false},
		{"pr", config.MergePR, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.d.Config.MergePolicy, e.d.Config.LocalPush = tc.policy, tc.push
			local := localAhead(t, e)
			remote := testutil.Git(t, e.root, "rev-parse", "origin/main")
			if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
			want := remote
			if tc.wantLocal {
				want = local
			}
			if got := testutil.Git(t, e.plan(t).Worktree, "rev-parse", "HEAD"); got != want {
				t.Errorf("branch starts at %s, want %s (local main %s, origin %s)", got, want, local, remote)
			}
		})
	}
}
